package infrastructure

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/truckmoov/services-go/internal/tracking/application"
	"github.com/truckmoov/services-go/pkg/identity"
)

const (
	snapshotTimeout  = 5 * time.Second
	snapshotPageSize = 5000
	snapshotMaxPages = 1000
)

type SuspensionSnapshotClient struct {
	authURL  string
	fleetURL string
	getter   serviceGetter
}

func NewSuspensionSnapshotClient(authURL, fleetURL string, caller *identity.Caller) *SuspensionSnapshotClient {
	return &SuspensionSnapshotClient{
		authURL:  trimURL(authURL),
		fleetURL: trimURL(fleetURL),
		getter:   newServiceGetter(caller, snapshotTimeout),
	}
}

func (c *SuspensionSnapshotClient) Load(ctx context.Context) (application.SuspensionSnapshot, error) {
	tenants, owners, err := c.loadTenants(ctx)
	if err != nil {
		return application.SuspensionSnapshot{}, fmt.Errorf("suspended tenants: %w", err)
	}
	imeis, err := c.loadDevices(ctx)
	if err != nil {
		return application.SuspensionSnapshot{}, fmt.Errorf("suspended devices: %w", err)
	}
	return application.SuspensionSnapshot{Tenants: tenants, IMEIs: imeis, OwnerOperators: owners}, nil
}

func (c *SuspensionSnapshotClient) loadTenants(ctx context.Context) (tenants, owners map[string]struct{}, err error) {
	var page struct {
		Tenants []struct {
			TenantID string `json:"tenantId"`
		} `json:"tenants"`
		OwnerOperatorTenants []string `json:"ownerOperatorTenants"`
	}
	if err := c.getter.get(ctx, c.authURL+"/auth/internal/suspensions", "auth", &page); err != nil {
		return nil, nil, err
	}
	tenants = make(map[string]struct{}, len(page.Tenants))
	for _, tenant := range page.Tenants {
		addTrimmed(tenants, tenant.TenantID)
	}
	owners = make(map[string]struct{}, len(page.OwnerOperatorTenants))
	for _, id := range page.OwnerOperatorTenants {
		addTrimmed(owners, id)
	}
	return tenants, owners, nil
}

func (c *SuspensionSnapshotClient) loadDevices(ctx context.Context) (map[string]struct{}, error) {
	imeis := map[string]struct{}{}
	cursor := ""
	for pages := 0; pages < snapshotMaxPages; pages++ {
		var page struct {
			Devices []struct {
				IMEI string `json:"imei"`
			} `json:"devices"`
			NextCursor *string `json:"nextCursor"`
		}
		endpoint := fmt.Sprintf("%s/fleet/internal/suspended-devices?limit=%d&cursor=%s", c.fleetURL, snapshotPageSize, url.QueryEscape(cursor))
		if err := c.getter.get(ctx, endpoint, "fleet", &page); err != nil {
			return nil, err
		}
		for _, device := range page.Devices {
			addTrimmed(imeis, device.IMEI)
		}
		if page.NextCursor == nil || *page.NextCursor == "" {
			return imeis, nil
		}
		cursor = *page.NextCursor
	}
	return nil, fmt.Errorf("more than %d pages", snapshotMaxPages)
}

func addTrimmed(set map[string]struct{}, value string) {
	if value = strings.TrimSpace(value); value != "" {
		set[value] = struct{}{}
	}
}
