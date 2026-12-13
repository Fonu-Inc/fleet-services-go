package application

import (
	"context"
	"encoding/base64"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/truckmoov/services-go/internal/notification/domain"
	"github.com/truckmoov/services-go/pkg/eventbus"
)

func vectorEnvelope(withAttachment bool) eventbus.EventEnvelope {
	data := map[string]any{
		"channel":           "email",
		"recipient":         "ops@carrier.ng",
		"notification_type": "invoice",
		"content":           "Your invoice\n\n<p>Paid</p>",
	}
	if withAttachment {
		data["attachments"] = []any{map[string]any{
			"filename": "Invoice-INV-1.pdf", "content_type": "application/pdf", "content_base64": "JVBERi0xLjQK",
		}}
	}
	return eventbus.EventEnvelope{ID: "evt-1", TenantID: "00000000-0000-0000-0000-000000000000", Data: data}
}

// The same vectors are asserted in libs/shared/eventbus notification-signature.spec.ts.
func TestSignatureVectorsMatchTypeScript(t *testing.T) {
	if got := SignatureFor(testSigningSecret, vectorEnvelope(false)); got != "8be44211d3ca54c31113f1cf0eb3cdf1991b5b7d8d4b2794fce60210b97ed694" {
		t.Fatalf("signature without attachments changed: %s", got)
	}
	if got := SignatureFor(testSigningSecret, vectorEnvelope(true)); got != "793e7cd25989173d2a955cadb85ff544e39724bf9a12a34ebea8d12452d6b12f" {
		t.Fatalf("signature with attachments: %s", got)
	}
}

func TestEmptyAttachmentListSignsLikeNone(t *testing.T) {
	envelope := vectorEnvelope(false)
	plain := SignatureFor(testSigningSecret, envelope)
	envelope.Data["attachments"] = []any{}
	if SignatureFor(testSigningSecret, envelope) != plain {
		t.Fatal("an empty attachment list must sign like no attachments")
	}
}

func attachmentUseCase(provider MessageProvider, repo *fakeOutboxRepository, log *recordingDeliveryLog) *ConsumeNotificationUseCase {
	send := NewSendMessageUseCase(repo, provider, &fakeDeliveryPublisher{}, log, nil,
		fixedNotificationClock{now: time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)}, fixedNotificationIDGenerator{id: "1"}, "default")
	return NewConsumeNotificationUseCase(send, testSigningSecret, slog.Default())
}

func attachmentEnvelope(channel string, data []byte) eventbus.EventEnvelope {
	envelope := makeNotificationEnvelope("ops@carrier.ng", "Your invoice\n\n<p>Paid</p>", channel)
	envelope.Data["withhold_body"] = true
	envelope.Data["attachments"] = []any{map[string]any{
		"filename": "Invoice-INV-1.pdf", "content_type": "application/pdf", "content_base64": base64.StdEncoding.EncodeToString(data),
	}}
	return signedEnvelope(envelope)
}

func TestConsumeCarriesAttachmentsToTheProviderOnly(t *testing.T) {
	repo := newFakeOutboxRepository()
	log := &recordingDeliveryLog{}
	provider := &capturingProvider{}
	pdf := []byte("%PDF-1.4 invoice")
	if err := attachmentUseCase(provider, repo, log).Handle(context.Background(), attachmentEnvelope("email", pdf)); err != nil {
		t.Fatalf("handle: %v", err)
	}
	if len(provider.attachments) != 1 || string(provider.attachments[0].Data) != string(pdf) || provider.attachments[0].Filename != "Invoice-INV-1.pdf" {
		t.Fatalf("provider attachments: %+v", provider.attachments)
	}
	for _, message := range repo.data {
		if strings.Contains(message.Content, "PDF") || !message.Masked {
			t.Fatalf("outbox holds more than the subject or is retryable: %+v", message)
		}
	}
	for _, entry := range log.entries {
		if strings.Contains(entry.Content, "PDF") {
			t.Fatalf("delivery log holds the attachment: %+v", entry)
		}
	}
}

func TestConsumeRejectsTamperedAttachments(t *testing.T) {
	provider := &capturingProvider{}
	envelope := attachmentEnvelope("email", []byte("%PDF-1.4 invoice"))
	envelope.Data["attachments"].([]any)[0].(map[string]any)["content_base64"] = base64.StdEncoding.EncodeToString([]byte("other"))
	if err := attachmentUseCase(provider, newFakeOutboxRepository(), nil).Handle(context.Background(), envelope); err != nil {
		t.Fatalf("handle: %v", err)
	}
	if provider.calls != 0 {
		t.Fatal("a tampered attachment was sent")
	}
}

func TestConsumeRefusesOversizedOrNonEmailAttachments(t *testing.T) {
	for name, envelope := range map[string]eventbus.EventEnvelope{
		"oversized": attachmentEnvelope("email", make([]byte, domain.MaxAttachmentBytes+1)),
		"whatsapp":  attachmentEnvelope("whatsapp", []byte("%PDF")),
	} {
		provider := &capturingProvider{}
		if err := attachmentUseCase(provider, newFakeOutboxRepository(), nil).Handle(context.Background(), envelope); err != nil {
			t.Fatalf("%s: handle: %v", name, err)
		}
		if provider.calls != 0 {
			t.Fatalf("%s: sent", name)
		}
	}
}

// Same vector as "covers the image url" in notification-signature.test.ts.
func TestImageURLSignatureMatchesTypeScript(t *testing.T) {
	envelope := eventbus.EventEnvelope{ID: "evt-1", TenantID: "00000000-0000-0000-0000-000000000000", Data: map[string]any{
		"channel":           "whatsapp",
		"recipient":         "+2347014452219",
		"notification_type": "installer_en_route",
		"content":           "TruckMoov: Ada is on the way.",
		"image_url":         "https://storage.example/photo.jpg?sig=1",
	}}
	if got := SignatureFor(testSigningSecret, envelope); got != "c4b7fc4563aae12cf0a1bdb550641da7436b64feb3d528f7f333ae8f48178a8e" {
		t.Fatalf("signature with image url: %s", got)
	}
}
