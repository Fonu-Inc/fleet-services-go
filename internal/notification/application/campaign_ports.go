package application

import (
	"context"
	"time"

	"github.com/truckmoov/services-go/internal/notification/domain"
)

type CampaignRepository interface {
	EnsureSchema(ctx context.Context) error
	SaveCampaign(ctx context.Context, campaign domain.Campaign) (domain.Campaign, error)
	SaveCampaignIfStatus(ctx context.Context, campaign domain.Campaign, expected string) (bool, error)
	FindCampaign(ctx context.Context, tenantID, campaignID string) (domain.Campaign, bool, error)
	ListCampaigns(ctx context.Context, query ListCampaignsQuery) ([]domain.Campaign, int, error)
	ClaimCampaign(ctx context.Context, tenantID, campaignID string, at, staleBefore time.Time) (domain.Campaign, bool, error)
	ListDueCampaigns(ctx context.Context, now, staleBefore time.Time, limit int) ([]domain.Campaign, error)

	SaveRecipients(ctx context.Context, recipients []domain.CampaignRecipient) error
	SaveRecipient(ctx context.Context, recipient domain.CampaignRecipient) error
	ListRecipients(ctx context.Context, tenantID, campaignID string) ([]domain.CampaignRecipient, error)
	ClaimRecipient(ctx context.Context, tenantID, recipientID, from string, at time.Time) (bool, error)
	FailInterruptedRecipients(ctx context.Context, tenantID, campaignID string, staleBefore, at time.Time) error
	ClaimInterruptedForRetry(ctx context.Context, interruptedBefore, at time.Time, limit int) ([]domain.CampaignRecipient, error)
	ReleaseAutoRetry(ctx context.Context, tenantID string, recipientIDs []string) error
	FindRecipientByProviderMessageID(ctx context.Context, providerMessageID string) (domain.CampaignRecipient, bool, error)
	SummarizeAll(ctx context.Context, tenantID string) (domain.CampaignProgress, error)
}

type ListCampaignsQuery struct {
	TenantID string
	Status   string
	Query    string
	Page     int
	Limit    int
}

type SuppressionRepository interface {
	EnsureSchema(ctx context.Context) error
	IsSuppressed(ctx context.Context, tenantID, destination string) (bool, error)
	Suppress(ctx context.Context, tenantID, destination, reason string) error
	Release(ctx context.Context, tenantID, destination string) error
}
