package application

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/truckmoov/services-go/internal/notification/domain"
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
