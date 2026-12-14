package application

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/truckmoov/services-go/internal/notification/domain"
	"github.com/truckmoov/services-go/pkg/eventbus"
)

type failingClaims struct{}

func (failingClaims) Claim(context.Context, string, time.Duration) (bool, error) {
	return false, errors.New("redis down")
}

func (failingClaims) Release(context.Context, string) error { return nil }

func dedupeSendUseCase(claims EventClaimStore, provider *fakeMessageProvider) *SendMessageUseCase {
	clock := fixedNotificationClock{now: time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)}
	return NewSendMessageUseCase(newFakeOutboxRepository(), provider, &fakeDeliveryPublisher{}, nil, nil, clock, fixedNotificationIDGenerator{id: "1"}, "default").
		WithEmailDedupe(NewEmailDeduper(claims, 0, 0, slog.Default()))
}

func emailCommand(recipient, content string) SendMessageCommand {
	return SendMessageCommand{TenantID: "system", Channel: "email", Recipient: recipient, Content: content, NotificationType: "onboarding_new_application_alert", SystemManaged: true}
}

func TestEmailDedupeSkipsSameInboxSameContent(t *testing.T) {
	provider := &fakeMessageProvider{status: "sent"}
	uc := dedupeSendUseCase(newFakeEventClaims(), provider)

	for _, to := range []string{"ops@truckmoov.com", "OPS@truckmoov.com", " ops@TruckMoov.com "} {
		if _, err := uc.Execute(context.Background(), emailCommand(to, "New FleetPro application\n\n<p>body</p>")); err != nil {
			t.Fatal(err)
		}
	}
	if provider.calls != 1 {
		t.Fatalf("provider calls = %d, want 1", provider.calls)
	}
}

func TestEmailDedupeSendsDifferentBodyOrRecipient(t *testing.T) {
	provider := &fakeMessageProvider{status: "sent"}
	uc := dedupeSendUseCase(newFakeEventClaims(), provider)

	commands := []SendMessageCommand{
		emailCommand("a@truckmoov.com", "Subject\n\none"),
		emailCommand("a@truckmoov.com", "Subject\n\ntwo"),
		emailCommand("b@truckmoov.com", "Subject\n\none"),
		emailCommand("a@truckmoov.com", "Other\n\none"),
	}
	for _, command := range commands {
		if _, err := uc.Execute(context.Background(), command); err != nil {
			t.Fatal(err)
		}
	}
	if provider.calls != 4 {
		t.Fatalf("provider calls = %d, want 4", provider.calls)
	}
}

func TestEmailDedupeKeyIncludesAttachments(t *testing.T) {
	a := EmailContentKey("a@x.com", "S\n\nB", []domain.Attachment{{Filename: "a.pdf", ContentType: "application/pdf", Data: []byte("1")}})
	b := EmailContentKey("a@x.com", "S\n\nB", []domain.Attachment{{Filename: "a.pdf", ContentType: "application/pdf", Data: []byte("2")}})
	if a == b || a == EmailContentKey("a@x.com", "S\n\nB", nil) {
		t.Fatal("attachments must change the key")
	}
}

func TestEmailDedupeReleasesAfterFailedSend(t *testing.T) {
	provider := &fakeMessageProvider{status: "failed", err: errTestProviderFailed}
	uc := dedupeSendUseCase(newFakeEventClaims(), provider)
	command := emailCommand("a@truckmoov.com", "S\n\nB")

	_, _ = uc.Execute(context.Background(), command)
	provider.err, provider.status = nil, "sent"
	if _, err := uc.Execute(context.Background(), command); err != nil {
		t.Fatal(err)
	}
	if provider.calls != 2 {
		t.Fatalf("provider calls = %d, want 2", provider.calls)
	}
}

func TestEmailDedupeFailsOpenWhenStoreErrors(t *testing.T) {
	provider := &fakeMessageProvider{status: "sent"}
	uc := dedupeSendUseCase(failingClaims{}, provider)
	command := emailCommand("a@truckmoov.com", "S\n\nB")

	for range 2 {
		if _, err := uc.Execute(context.Background(), command); err != nil {
			t.Fatal(err)
		}
	}
	if provider.calls != 2 {
		t.Fatalf("provider calls = %d, want 2", provider.calls)
	}
}

func TestEmailDedupeLeavesOtherChannelsAlone(t *testing.T) {
	provider := &fakeMessageProvider{status: "sent"}
	uc := dedupeSendUseCase(newFakeEventClaims(), provider)
	command := SendMessageCommand{TenantID: "t", Channel: "sms", Recipient: "+2348000000000", Content: "hi"}

	for range 2 {
		if _, err := uc.Execute(context.Background(), command); err != nil {
			t.Fatal(err)
		}
	}
	if provider.calls != 2 {
		t.Fatalf("provider calls = %d, want 2", provider.calls)
	}
}

func emailEnvelope(id, recipient, content, dedupeKey string) eventbus.EventEnvelope {
	data := map[string]any{"recipient": recipient, "content": content, "channel": "email", "notification_type": "onboarding_new_application_alert"}
	if dedupeKey != "" {
		data["dedupe_key"] = dedupeKey
	}
	return signedEnvelope(eventbus.EventEnvelope{ID: id, TenantID: "system", Data: data})
}

func TestEmailDedupeSkipsRedeliveredEvent(t *testing.T) {
	provider := &fakeMessageProvider{status: "sent"}
	claims := newFakeEventClaims()
	uc := NewConsumeNotificationUseCase(dedupeSendUseCase(claims, provider), testSigningSecret, slog.Default())
	event := emailEnvelope("evt-1", "a@truckmoov.com", "S\n\nB", "")

	for range 2 {
		if err := uc.Handle(context.Background(), event); err != nil {
			t.Fatal(err)
		}
	}
	if provider.calls != 1 {
		t.Fatalf("provider calls = %d, want 1", provider.calls)
	}
	if !claims.held["email-event:evt-1"] {
		t.Fatal("event id was not claimed")
	}
}

func TestEmailDedupeSkipsSameCallerKeyAcrossEvents(t *testing.T) {
	provider := &fakeMessageProvider{status: "sent"}
	claims := newFakeEventClaims()
	uc := NewConsumeNotificationUseCase(dedupeSendUseCase(claims, provider), testSigningSecret, slog.Default())
	key := "onboarding_new_application_alert:APP-1:a@truckmoov.com"

	if err := uc.Handle(context.Background(), emailEnvelope("evt-1", "a@truckmoov.com", "S\n\nB", key)); err != nil {
		t.Fatal(err)
	}
	if err := uc.Handle(context.Background(), emailEnvelope("evt-2", "a@truckmoov.com", "S\n\nB changed", key)); err != nil {
		t.Fatal(err)
	}
	if provider.calls != 1 {
		t.Fatalf("provider calls = %d, want 1", provider.calls)
	}
	if claims.held["email-event:evt-2"] {
		t.Fatal("a skipped event must give its id claim back")
	}
}

func TestEmailDedupeReleasesEventClaimsAfterFailedSend(t *testing.T) {
	provider := &fakeMessageProvider{status: "failed", err: errTestProviderFailed}
	claims := newFakeEventClaims()
	uc := NewConsumeNotificationUseCase(dedupeSendUseCase(claims, provider), testSigningSecret, slog.Default())

	if err := uc.Handle(context.Background(), emailEnvelope("evt-1", "a@truckmoov.com", "S\n\nB", "k")); err == nil {
		t.Fatal("expected the failed send to surface for redelivery")
	}
	if len(claims.held) != 0 {
		t.Fatalf("claims left after failure: %v", claims.held)
	}
}

func TestSignatureCoversDedupeKey(t *testing.T) {
	event := emailEnvelope("evt-1", "a@truckmoov.com", "S\n\nB", "k1")
	event.Data["dedupe_key"] = "k2"
	if verifyNotification(testSigningSecret, event) == nil {
		t.Fatal("a changed dedupe_key must break the signature")
	}
}

func TestDedupeKeySignatureVectorMatchesTypeScript(t *testing.T) {
	envelope := vectorEnvelope(false)
	envelope.Data["dedupe_key"] = "invoice:INV-1"
	if got := SignatureFor(testSigningSecret, envelope); got != "d374580b59fb4561101197ffa6aa0661e1d2d994568d4733a0e3b0be2364b995" {
		t.Fatalf("signature with dedupe_key: %s", got)
	}
}

func TestHashRecipientIgnoresCase(t *testing.T) {
	if HashRecipient("A@X.com") != HashRecipient("a@x.com") || HashRecipient("a@x.com") == "a@x.com" {
		t.Fatal("recipient hash must be case-insensitive and not the address")
	}
}
