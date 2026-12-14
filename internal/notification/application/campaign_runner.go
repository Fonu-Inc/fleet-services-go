package application

import (
	"context"
	"errors"
	"time"

	"github.com/truckmoov/services-go/internal/notification/domain"
)

const (
	dueCampaignPage       = 100
	interruptedRetryDelay = 15 * time.Minute
)

type CampaignRunner struct {
	repository CampaignRepository
	send       *SendCampaignUseCase
	clock      Clock
}

func NewCampaignRunner(repository CampaignRepository, send *SendCampaignUseCase, clock Clock) *CampaignRunner {
	return &CampaignRunner{repository: repository, send: send, clock: clock}
}

func (r *CampaignRunner) RunDue(ctx context.Context) (int, error) {
	now := r.clock.Now()
	due, err := r.repository.ListDueCampaigns(ctx, now, now.Add(-campaignStaleAfter), dueCampaignPage)
	if err != nil {
		return 0, err
	}
	started := 0
	var failures error
	for _, campaign := range due {
		_, err := r.send.Execute(ctx, SendCampaignCommand{TenantID: campaign.TenantID, CampaignID: campaign.ID, Scheduled: true})
		if errors.Is(err, ErrCampaignAlreadyRunning) || errors.Is(err, ErrCampaignNotFound) || errors.Is(err, ErrCampaignCancelled) {
			continue
		}
		started++
		failures = errors.Join(failures, err)
	}
	return started, failures
}

func (r *CampaignRunner) RetryInterrupted(ctx context.Context) (int, error) {
	now := r.clock.Now()
	claimed, err := r.repository.ClaimInterruptedForRetry(ctx, now.Add(-interruptedRetryDelay), now, dueCampaignPage)
	if err != nil {
		return 0, err
	}
	retried := 0
	var failures error
	for _, group := range groupByCampaign(claimed) {
		_, err := r.send.Execute(ctx, SendCampaignCommand{TenantID: group.tenantID, CampaignID: group.campaignID, RetryFailedOnly: true, RecipientIDs: group.recipientIDs})
		if err != nil && givesRetryBack(err) {
			failures = errors.Join(failures, err, r.repository.ReleaseAutoRetry(ctx, group.tenantID, group.recipientIDs))
			continue
		}
		retried++
		failures = errors.Join(failures, err)
	}
	return retried, failures
}

func givesRetryBack(err error) bool {
	return !errors.Is(err, ErrCampaignCancelled) && !errors.Is(err, ErrCampaignNotFound) && !errors.Is(err, ErrInsufficientFunds)
}

type campaignRecipientGroup struct {
	tenantID     string
	campaignID   string
	recipientIDs []string
}

func groupByCampaign(recipients []domain.CampaignRecipient) []*campaignRecipientGroup {
	groups := []*campaignRecipientGroup{}
	index := map[string]*campaignRecipientGroup{}
	for _, recipient := range recipients {
		key := recipient.TenantID + "|" + recipient.CampaignID
		group, ok := index[key]
		if !ok {
			group = &campaignRecipientGroup{tenantID: recipient.TenantID, campaignID: recipient.CampaignID}
			index[key] = group
			groups = append(groups, group)
		}
		group.recipientIDs = append(group.recipientIDs, recipient.ID)
	}
	return groups
}
