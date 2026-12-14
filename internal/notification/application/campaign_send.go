package application

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/truckmoov/services-go/internal/notification/domain"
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
