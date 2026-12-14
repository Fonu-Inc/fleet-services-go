package application

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/truckmoov/services-go/internal/notification/domain"
)

func (f *PushFanout) pushWithLimits(ctx context.Context, event pushEvent, userID string) error {
	coalesce := "push-coalesce|" + userID + "|" + event.coalesceKey
	first, err := f.claims.Claim(ctx, coalesce, f.limits.CoalesceWindow)
	if err != nil || !first {
		return err
	}
	capKey := "push-cap|" + userID
	count, err := f.counter.Increment(ctx, capKey, f.limits.UserCapWindow)
	if err != nil {
		warnOnError("event_claim_release_failed", f.claims.Release(ctx, coalesce))
		return err
	}
	message := event.message
	if held := count - int64(f.limits.UserCap); held > 0 {
		if !digestStep(held) {
			return nil
		}
		message = digestMessage(userID, held)
	}
	if message.CollapseKey == "" {
		message.CollapseKey = event.coalesceKey
	}
	messageID := "push_" + strings.ReplaceAll(event.eventID+"_"+userID, "|", "_")
	message.DeliveryID = messageID
	content, err := json.Marshal(message)
	if err == nil {
		_, err = f.send.Execute(ctx, SendMessageCommand{
			TenantID:         event.tenantID,
			Channel:          domain.ChannelPush,
			Recipient:        userID,
			Content:          string(content),
			NotificationType: "push_" + message.Kind,
			MessageID:        messageID,
		})
	}
	if err != nil {
		// A failed attempt must not use up the cap, or retries of one event silence the window.
		warnOnError("event_claim_release_failed", f.claims.Release(ctx, coalesce))
		warnOnError("push_cap_decrement_failed", f.counter.Decrement(ctx, capKey))
	}
	return err
}

func digestStep(held int64) bool {
	switch held {
	case 1, 5, 10, 25, 50:
		return true
	default:
		return held >= 100 && held%100 == 0
	}
}

func digestMessage(userID string, held int64) domain.PushMessage {
	body := fmt.Sprintf("%d more updates — open Fleet Pro", held)
	if held == 1 {
		body = "1 more update — open Fleet Pro"
	}
	return domain.PushMessage{
		Title:       "Fleet Pro",
		Body:        body,
		Kind:        domain.PushKindAlert,
		Category:    pushDigestCategory,
		CollapseKey: "digest:" + userID,
	}
}
