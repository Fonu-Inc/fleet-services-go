package application

import (
	"context"

	"github.com/truckmoov/services-go/internal/notification/domain"
)

func sendViaProvider(ctx context.Context, provider MessageProvider, tenantID, channel, recipient, content string) (domain.MessageSendResult, error) {
	if tracked, ok := provider.(TrackedMessageProvider); ok {
		return tracked.SendTracked(ctx, tenantID, channel, recipient, content)
	}
	status, err := provider.Send(ctx, tenantID, channel, recipient, content)
	return domain.MessageSendResult{Status: status}, err
}
