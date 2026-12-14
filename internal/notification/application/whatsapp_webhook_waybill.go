package application

import (
	"context"
	"strings"
	"time"

	"github.com/truckmoov/services-go/pkg/activitylog"
)

// Best-effort: a failure here must not fail the webhook, which Meta would retry.
func (u *HandleWhatsAppWebhookUseCase) captureWaybillFromMessage(ctx context.Context, tenantID, mediaID, senderPhone string, receivedAt time.Time) {
	if u.mediaDownloader == nil || u.waybillClient == nil {
		return
	}

	image, contentType, err := u.mediaDownloader.DownloadMedia(ctx, tenantID, mediaID)
	if err != nil {
		u.publishActivity(ctx, activitylog.PublishCommand{
			TenantID:   tenantID,
			Service:    "notification",
			Action:     "whatsapp.waybill_capture_failed",
			EntityType: "message",
			EntityID:   mediaID,
			Summary:    "Could not download a WhatsApp photo for waybill capture",
			ActorID:    senderPhone,
			ActorRole:  "driver",
			OccurredAt: receivedAt,
			Metadata:   map[string]any{"stage": "download", "error": err.Error()},
		})
		return
	}

	filename := mediaID + imageExtensionFor(contentType)
	if err := u.waybillClient.CaptureWaybillFromWhatsApp(ctx, tenantID, image, filename, contentType, senderPhone); err != nil {
		u.publishActivity(ctx, activitylog.PublishCommand{
			TenantID:   tenantID,
			Service:    "notification",
			Action:     "whatsapp.waybill_capture_failed",
			EntityType: "message",
			EntityID:   mediaID,
			Summary:    "Could not hand a WhatsApp photo to fleet as a waybill",
			ActorID:    senderPhone,
			ActorRole:  "driver",
			OccurredAt: receivedAt,
			Metadata:   map[string]any{"stage": "capture", "error": err.Error()},
		})
		return
	}

	u.publishActivity(ctx, activitylog.PublishCommand{
		TenantID:   tenantID,
		Service:    "notification",
		Action:     "whatsapp.waybill_captured",
		EntityType: "message",
		EntityID:   mediaID,
		Summary:    "Captured a waybill from a WhatsApp photo",
		ActorID:    senderPhone,
		ActorRole:  "driver",
		OccurredAt: receivedAt,
	})
}

func imageExtensionFor(contentType string) string {
	switch strings.ToLower(strings.TrimSpace(contentType)) {
	case "image/png":
		return ".png"
	default:
		return ".jpg"
	}
}
