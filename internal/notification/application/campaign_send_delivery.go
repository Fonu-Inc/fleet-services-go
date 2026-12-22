package application

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/truckmoov/services-go/internal/notification/domain"
	"github.com/truckmoov/services-go/pkg/identity"
)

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
	usageCtx := domain.WithMessageUsage(ctx, domain.MessageUsage{
		Purpose: domain.NotificationTypeCampaign, TenantID: usageTenant(campaign.TenantID, ""), SubjectType: "campaign", SubjectID: campaign.ID,
		MessageID: campaignChargeReference(campaign.ID, recipient),
	})
	if recipient.Channel == "whatsapp" {
		if u.templateProvider == nil {
			return "", errors.New("no whatsapp template provider is configured")
		}
		result, err := u.templateProvider.SendTemplate(usageCtx, domain.WhatsAppTemplateMessageRequest{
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
	if _, err := u.provider.Send(usageCtx, campaign.TenantID, recipient.Channel, recipient.Destination, body); err != nil {
		return "", err
	}
	return "", nil
}
