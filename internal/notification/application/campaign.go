package application

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/truckmoov/services-go/internal/notification/domain"
	"github.com/truckmoov/services-go/pkg/identity"
)

var (
	ErrCampaignNotFound       = errors.New("campaign not found")
	ErrCampaignAlreadyRunning = errors.New("campaign already running")
	ErrCampaignCancelled      = errors.New("campaign was cancelled")
)

const (
	campaignStaleAfter     = 15 * time.Minute
	campaignSendWorkers    = 4
	campaignSettleAttempts = 3
	maxCampaignRefusals    = 3
)

type CampaignRecipientInput struct {
	DriverID    string
	Channel     string
	Destination string
}

type CreateCampaignCommand struct {
	TenantID     string
	Name         string
	Channels     []string
	Bodies       map[string]string
	TemplateName string
	ScheduledFor *time.Time
	Recipients   []CampaignRecipientInput
}

type CreateCampaignUseCase struct {
	repository  CampaignRepository
	suppression SuppressionRepository
	clock       Clock
	idGenerator IDGenerator
}

func NewCreateCampaignUseCase(
	repository CampaignRepository,
	suppression SuppressionRepository,
	clock Clock,
	idGenerator IDGenerator,
) *CreateCampaignUseCase {
	return &CreateCampaignUseCase{repository: repository, suppression: suppression, clock: clock, idGenerator: idGenerator}
}

func (u *CreateCampaignUseCase) Execute(ctx context.Context, command CreateCampaignCommand) (domain.Campaign, error) {
	if len(command.Recipients) == 0 {
		return domain.Campaign{}, errors.New("a campaign needs at least one recipient")
	}

	now := u.clock.Now()
	status := domain.CampaignStatusDraft
	if command.ScheduledFor != nil {
		status = domain.CampaignStatusScheduled
	}

	campaign, err := domain.NewCampaign(domain.Campaign{
		ID:           u.idGenerator.New("cmp"),
		TenantID:     command.TenantID,
		Name:         command.Name,
		Channels:     command.Channels,
		Bodies:       command.Bodies,
		TemplateName: command.TemplateName,
		Status:       status,
		ScheduledFor: command.ScheduledFor,
		CreatedAt:    now,
		UpdatedAt:    now,
	})
	if err != nil {
		return domain.Campaign{}, err
	}

	saved, err := u.repository.SaveCampaign(ctx, campaign)
	if err != nil {
		return domain.Campaign{}, fmt.Errorf("save campaign: %w", err)
	}

	recipients := make([]domain.CampaignRecipient, 0, len(command.Recipients))
	for _, input := range command.Recipients {
		channel := strings.ToLower(strings.TrimSpace(input.Channel))
		destination := strings.TrimSpace(input.Destination)
		if destination == "" || !domain.IsCampaignChannel(channel) {
			continue
		}

		state := domain.RecipientStateQueued
		failureReason := ""
		suppressed, err := u.suppression.IsSuppressed(ctx, command.TenantID, destination)
		if err != nil {
			return domain.Campaign{}, fmt.Errorf("check suppression: %w", err)
		}
		if suppressed {
			state = domain.RecipientStateSuppressed
			failureReason = "recipient opted out"
		}

		recipients = append(recipients, domain.CampaignRecipient{
			ID:            u.idGenerator.New("cmr"),
			CampaignID:    saved.ID,
			TenantID:      command.TenantID,
			DriverID:      strings.TrimSpace(input.DriverID),
			Channel:       channel,
			Destination:   destination,
			State:         state,
			FailureReason: failureReason,
			CreatedAt:     now,
			UpdatedAt:     now,
		})
	}

	if len(recipients) == 0 {
		return domain.Campaign{}, errors.New("no reachable recipients on the selected channels")
	}
	if err := u.repository.SaveRecipients(ctx, recipients); err != nil {
		return domain.Campaign{}, fmt.Errorf("save campaign recipients: %w", err)
	}

	return saved, nil
}

type SendCampaignCommand struct {
	TenantID        string
	CampaignID      string
	RetryFailedOnly bool
	InterruptedOnly bool
	RecipientIDs    []string
	Scheduled       bool
}

type SendCampaignResult struct {
	Campaign  domain.Campaign
	Progress  domain.CampaignProgress
	Attempted int
}

type SendCampaignUseCase struct {
	repository       CampaignRepository
	suppression      SuppressionRepository
	provider         MessageProvider
	templateProvider WhatsAppTemplateMessageProvider
	templateLanguage string
	usageCharger     UsageCharger
	clock            Clock
	pauseNotifier    CampaignPauseNotifier
}

type CampaignPauseNotifier interface {
	CampaignPaused(ctx context.Context, campaign domain.Campaign)
}

func (u *SendCampaignUseCase) WithPauseNotifier(notifier CampaignPauseNotifier) *SendCampaignUseCase {
	u.pauseNotifier = notifier
	return u
}

func NewSendCampaignUseCase(
	repository CampaignRepository,
	suppression SuppressionRepository,
	provider MessageProvider,
	templateProvider WhatsAppTemplateMessageProvider,
	templateLanguage string,
	usageCharger UsageCharger,
	clock Clock,
) *SendCampaignUseCase {
	language := strings.TrimSpace(templateLanguage)
	if language == "" {
		language = "en"
	}
	return &SendCampaignUseCase{
		repository:       repository,
		suppression:      suppression,
		provider:         provider,
		templateProvider: templateProvider,
		templateLanguage: language,
		usageCharger:     usageCharger,
		clock:            clock,
	}
}

func (u *SendCampaignUseCase) Execute(ctx context.Context, command SendCampaignCommand) (SendCampaignResult, error) {
	campaign, found, err := u.repository.FindCampaign(ctx, command.TenantID, command.CampaignID)
	if err != nil {
		return SendCampaignResult{}, err
	}
	if !found {
		return SendCampaignResult{}, ErrCampaignNotFound
	}
	if campaign.Status == domain.CampaignStatusCancelled {
		return SendCampaignResult{}, ErrCampaignCancelled
	}

	command.RetryFailedOnly = command.RetryFailedOnly || command.InterruptedOnly
	prior := campaign.Status
	from := domain.RecipientStateFailed
	claimed := !command.RetryFailedOnly
	if claimed {
		from = domain.RecipientStateQueued
		var won bool
		campaign, won, err = u.claim(ctx, campaign)
		if err != nil || !won {
			return u.unclaimed(ctx, command, err)
		}
	}

	recipients, err := u.repository.ListRecipients(ctx, command.TenantID, command.CampaignID)
	if err != nil {
		return SendCampaignResult{}, err
	}
	pending := u.selectPending(recipients, command)
	if len(pending) == 0 && !claimed {
		return SendCampaignResult{Campaign: campaign, Progress: domain.SummarizeRecipients(recipients)}, nil
	}

	attempted, chargeErr := u.deliverAll(ctx, campaign, pending, from)
	result, err := u.settle(ctx, campaign, runOutcome{prior: prior, command: command, attempted: attempted, chargeErr: chargeErr})
	if err != nil {
		return SendCampaignResult{}, err
	}
	if chargeErr != nil && attempted == 0 {
		return SendCampaignResult{}, chargeErr
	}
	return result, chargeErr
}

func (u *SendCampaignUseCase) claim(ctx context.Context, campaign domain.Campaign) (domain.Campaign, bool, error) {
	now := u.clock.Now()
	staleBefore := now.Add(-campaignStaleAfter)
	claimed, won, err := u.repository.ClaimCampaign(ctx, campaign.TenantID, campaign.ID, now, staleBefore)
	if err != nil || !won {
		return domain.Campaign{}, false, err
	}
	if err := u.repository.FailInterruptedRecipients(ctx, campaign.TenantID, campaign.ID, staleBefore, now); err != nil {
		return domain.Campaign{}, false, fmt.Errorf("recover interrupted recipients: %w", err)
	}
	return claimed, true, nil
}

func (u *SendCampaignUseCase) unclaimed(ctx context.Context, command SendCampaignCommand, claimErr error) (SendCampaignResult, error) {
	if claimErr != nil {
		return SendCampaignResult{}, claimErr
	}
	campaign, found, err := u.repository.FindCampaign(ctx, command.TenantID, command.CampaignID)
	if err != nil {
		return SendCampaignResult{}, err
	}
	if !found {
		return SendCampaignResult{}, ErrCampaignNotFound
	}
	recipients, err := u.repository.ListRecipients(ctx, command.TenantID, command.CampaignID)
	if err != nil {
		return SendCampaignResult{}, err
	}
	if campaign.Status == domain.CampaignStatusSending && hasRecipientIn(recipients, domain.RecipientStateQueued) {
		return SendCampaignResult{}, ErrCampaignAlreadyRunning
	}
	return SendCampaignResult{Campaign: campaign, Progress: domain.SummarizeRecipients(recipients)}, nil
}

func hasRecipientIn(recipients []domain.CampaignRecipient, state string) bool {
	for _, recipient := range recipients {
		if recipient.State == state {
			return true
		}
	}
	return false
}

type runOutcome struct {
	prior     string
	command   SendCampaignCommand
	attempted int
	chargeErr error
}

func (u *SendCampaignUseCase) settle(ctx context.Context, campaign domain.Campaign, outcome runOutcome) (SendCampaignResult, error) {
	for range campaignSettleAttempts {
		recipients, err := u.repository.ListRecipients(ctx, campaign.TenantID, campaign.ID)
		if err != nil {
			return SendCampaignResult{}, err
		}
		next, paused := u.nextCampaignState(campaign, recipients, outcome)
		written, err := u.repository.SaveCampaignIfStatus(ctx, next, campaign.Status)
		if err != nil {
			return SendCampaignResult{}, fmt.Errorf("save campaign: %w", err)
		}
		if written {
			if paused && u.pauseNotifier != nil {
				u.pauseNotifier.CampaignPaused(ctx, next)
			}
			return SendCampaignResult{Campaign: next, Progress: domain.SummarizeRecipients(recipients), Attempted: outcome.attempted}, nil
		}
		reloaded, found, err := u.repository.FindCampaign(ctx, campaign.TenantID, campaign.ID)
		if err != nil {
			return SendCampaignResult{}, err
		}
		if !found {
			return SendCampaignResult{}, ErrCampaignNotFound
		}
		campaign = reloaded
		if !settlesFromRecipients(campaign.Status) {
			return SendCampaignResult{Campaign: campaign, Progress: domain.SummarizeRecipients(recipients), Attempted: outcome.attempted}, nil
		}
	}
	return SendCampaignResult{Campaign: campaign, Attempted: outcome.attempted}, nil
}

func settlesFromRecipients(status string) bool {
	switch status {
	case domain.CampaignStatusSending, domain.CampaignStatusCompleted, domain.CampaignStatusFailed:
		return true
	default:
		return false
	}
}

func (u *SendCampaignUseCase) nextCampaignState(campaign domain.Campaign, recipients []domain.CampaignRecipient, outcome runOutcome) (domain.Campaign, bool) {
	campaign.Status = domain.ResolveCampaignStatus(recipients)
	campaign.UpdatedAt = u.clock.Now()
	if outcome.chargeErr == nil {
		campaign.ConsecutiveRefusals = 0
		return campaign, false
	}
	if restoresOnRefusal(outcome.prior) {
		campaign.Status = outcome.prior
	}
	if !errors.Is(outcome.chargeErr, ErrInsufficientFunds) {
		return campaign, false
	}
	return countRefusal(campaign, outcome)
}

func restoresOnRefusal(prior string) bool {
	return prior == domain.CampaignStatusDraft || prior == domain.CampaignStatusScheduled || prior == domain.CampaignStatusPausedNoFunds
}

func countRefusal(campaign domain.Campaign, outcome runOutcome) (domain.Campaign, bool) {
	if outcome.attempted > 0 {
		campaign.ConsecutiveRefusals = 0
		return campaign, false
	}
	if !outcome.command.Scheduled {
		return campaign, false
	}
	campaign.ConsecutiveRefusals++
	if campaign.ConsecutiveRefusals < maxCampaignRefusals {
		return campaign, false
	}
	campaign.Status = domain.CampaignStatusPausedNoFunds
	return campaign, true
}

func (u *SendCampaignUseCase) deliverAll(
	ctx context.Context,
	campaign domain.Campaign,
	pending []domain.CampaignRecipient,
	from string,
) (int, error) {
	run := &deliveryRun{}
	jobs := make(chan domain.CampaignRecipient)
	var workers sync.WaitGroup
	for range campaignSendWorkers {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for recipient := range jobs {
				if run.stopped() {
					continue
				}
				run.record(u.deliverOne(ctx, campaign, recipient, from))
			}
		}()
	}
	for _, recipient := range pending {
		jobs <- recipient
	}
	close(jobs)
	workers.Wait()
	return run.result()
}

type deliveryRun struct {
	mu        sync.Mutex
	attempted int
	err       error
}

func (r *deliveryRun) stopped() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.err != nil
}

func (r *deliveryRun) record(attempted bool, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err != nil && r.err == nil {
		r.err = err
	}
	if attempted {
		r.attempted++
	}
}

func (r *deliveryRun) result() (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.attempted, r.err
}

func (u *SendCampaignUseCase) deliverOne(
	ctx context.Context,
	campaign domain.Campaign,
	recipient domain.CampaignRecipient,
	from string,
) (bool, error) {
	won, err := u.repository.ClaimRecipient(ctx, campaign.TenantID, recipient.ID, from, u.clock.Now())
	if err != nil {
		return false, fmt.Errorf("claim recipient: %w", err)
	}
	if !won {
		return false, nil
	}
	if err := u.deliver(ctx, campaign, &recipient); err != nil {
		recipient.State = from
		return false, errors.Join(err, u.repository.SaveRecipient(ctx, recipient))
	}
	recipient.Interrupted = false
	if err := u.repository.SaveRecipient(ctx, recipient); err != nil {
		return false, fmt.Errorf("save recipient: %w", err)
	}
	return true, nil
}

func (u *SendCampaignUseCase) selectPending(
	recipients []domain.CampaignRecipient,
	command SendCampaignCommand,
) []domain.CampaignRecipient {
	pending := make([]domain.CampaignRecipient, 0, len(recipients))
	for _, recipient := range recipients {
		if command.RetryFailedOnly {
			if wantsRetry(recipient, command) {
				pending = append(pending, recipient)
			}
			continue
		}
		if recipient.State == domain.RecipientStateQueued {
			pending = append(pending, recipient)
		}
	}
	return pending
}

func wantsRetry(recipient domain.CampaignRecipient, command SendCampaignCommand) bool {
	if !recipient.CanRetry() {
		return false
	}
	if command.InterruptedOnly && !recipient.Interrupted {
		return false
	}
	return len(command.RecipientIDs) == 0 || slices.Contains(command.RecipientIDs, recipient.ID)
}

func (u *SendCampaignUseCase) chargeRecipient(
	ctx context.Context,
	campaign domain.Campaign,
	recipient domain.CampaignRecipient,
) error {
	if u.usageCharger == nil || !IsBillable(recipient.Channel) || campaign.TenantID == identity.SystemTenantID {
		return nil
	}
	err := u.usageCharger.Charge(ctx, UsageCharge{
		TenantID:  campaign.TenantID,
		Channel:   recipient.Channel,
		Quantity:  1,
		Reason:    fmt.Sprintf("campaign %s over %s", campaign.Name, recipient.Channel),
		Reference: campaignChargeReference(campaign.ID, recipient),
	})
	if err != nil {
		return fmt.Errorf("charge campaign recipient: %w", err)
	}
	return nil
}

func campaignChargeReference(campaignID string, recipient domain.CampaignRecipient) string {
	return fmt.Sprintf("campaign:%s:%s:%s", campaignID, recipient.Channel, recipient.ID)
}

func (u *SendCampaignUseCase) deliver(
	ctx context.Context,
	campaign domain.Campaign,
	recipient *domain.CampaignRecipient,
) error {
	now := u.clock.Now()
	recipient.UpdatedAt = now

	// Re-checked at send time: an opt-out may have arrived since the campaign was built.
	suppressed, err := u.suppression.IsSuppressed(ctx, campaign.TenantID, recipient.Destination)
	if err != nil {
		return fmt.Errorf("check recipient opt-out: %w", err)
	}
	if suppressed {
		recipient.State = domain.RecipientStateSuppressed
		recipient.FailureReason = "recipient opted out"
		return nil
	}

	if err := u.chargeRecipient(ctx, campaign, *recipient); err != nil {
		return err
	}

	providerMessageID, sendErr := u.send(ctx, campaign, *recipient)
	if sendErr != nil {
		recipient.State = domain.RecipientStateFailed
		recipient.FailureReason = sendErr.Error()
		return nil
	}

	recipient.State = domain.RecipientStateSent
	recipient.FailureReason = ""
	recipient.ProviderMessageID = providerMessageID
	recipient.SentAt = &now
	return nil
}

func (u *SendCampaignUseCase) send(
	ctx context.Context,
	campaign domain.Campaign,
	recipient domain.CampaignRecipient,
) (string, error) {
	if recipient.Channel == "whatsapp" {
		if u.templateProvider == nil {
			return "", errors.New("no whatsapp template provider is configured")
		}
		result, err := u.templateProvider.SendTemplate(ctx, domain.WhatsAppTemplateMessageRequest{
			TenantID:  campaign.TenantID,
			Recipient: recipient.Destination,
			Name:      campaign.TemplateName,
			Language:  u.templateLanguage,
		})
		if err != nil {
			return "", err
		}
		return result.MessageID, nil
	}

	body := campaign.Bodies[recipient.Channel]
	if _, err := u.provider.Send(ctx, campaign.TenantID, recipient.Channel, recipient.Destination, body); err != nil {
		return "", err
	}
	return "", nil
}
