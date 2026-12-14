package application

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/truckmoov/services-go/internal/notification/domain"
)

type capturingProvider struct {
	calls       int
	content     string
	contentType string
	attachments []domain.Attachment
}

func (p *capturingProvider) Send(ctx context.Context, _, _, _, content string) (string, error) {
	p.calls++
	p.content = content
	p.contentType = domain.ContentTypeFrom(ctx)
	p.attachments = domain.AttachmentsFrom(ctx)
	return domain.StatusSent, nil
}

func newGroundworkUseCase(repository *fakeOutboxRepository, provider MessageProvider, log *recordingDeliveryLog) *SendMessageUseCase {
	if log == nil {
		log = &recordingDeliveryLog{}
	}
	return NewSendMessageUseCase(repository, provider, &fakeDeliveryPublisher{}, log, nil,
		fixedNotificationClock{now: time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)},
		fixedNotificationIDGenerator{id: "1"}, "tenant-default")
}

func TestSendSkipsAMessageAlreadySent(t *testing.T) {
	for _, status := range []string{domain.StatusSent, domain.StatusDelivered} {
		repository := newFakeOutboxRepository()
		repository.data["msg-evt-1"] = domain.OutboxMessage{ID: "msg-evt-1", TenantID: "system", Channel: "email", Recipient: "a@b.ng", Content: "hi", Status: status}
		provider := &capturingProvider{}
		message, err := newGroundworkUseCase(repository, provider, nil).Execute(context.Background(), SendMessageCommand{
			TenantID: "system", Channel: "email", Recipient: "a@b.ng", Content: "hi", MessageID: "msg-evt-1",
		})
		if err != nil || provider.calls != 0 || message.Status != status {
			t.Fatalf("%s: expected the stored message without a send, got calls=%d status=%s err=%v", status, provider.calls, message.Status, err)
		}
	}
}

func TestSendRetriesAMessageThatFailedBefore(t *testing.T) {
	repository := newFakeOutboxRepository()
	repository.data["msg-evt-1"] = domain.OutboxMessage{ID: "msg-evt-1", TenantID: "system", Channel: "email", Recipient: "a@b.ng", Content: "hi", Status: domain.StatusFailed}
	provider := &capturingProvider{}
	if _, err := newGroundworkUseCase(repository, provider, nil).Execute(context.Background(), SendMessageCommand{
		TenantID: "system", Channel: "email", Recipient: "a@b.ng", Content: "hi", MessageID: "msg-evt-1",
	}); err != nil || provider.calls != 1 {
		t.Fatalf("expected a fresh send, got calls=%d err=%v", provider.calls, err)
	}
}

func TestSendGuardIsPerTenant(t *testing.T) {
	repository := newFakeOutboxRepository()
	repository.data["msg-evt-1"] = domain.OutboxMessage{ID: "msg-evt-1", TenantID: "tenant-b", Channel: "email", Recipient: "a@b.ng", Content: "hi", Status: domain.StatusSent}
	provider := &capturingProvider{}
	if _, err := newGroundworkUseCase(repository, provider, nil).Execute(context.Background(), SendMessageCommand{
		TenantID: "tenant-a", Channel: "email", Recipient: "a@b.ng", Content: "hi", MessageID: "msg-evt-1",
	}); err != nil || provider.calls != 1 {
		t.Fatalf("another tenant's message must not suppress this send, calls=%d err=%v", provider.calls, err)
	}
}

func TestSendPassesHTMLToTheProvider(t *testing.T) {
	repository := newFakeOutboxRepository()
	provider := &capturingProvider{}
	message, err := newGroundworkUseCase(repository, provider, nil).Execute(context.Background(), SendMessageCommand{
		TenantID: "system", Channel: "email", Recipient: "a@b.ng", Content: "Welcome\n\n<p>Hi</p>", ContentType: "HTML",
	})
	if err != nil || provider.contentType != domain.ContentTypeHTML || message.ContentType != domain.ContentTypeHTML {
		t.Fatalf("expected html, got provider=%q stored=%q err=%v", provider.contentType, message.ContentType, err)
	}

	provider = &capturingProvider{}
	if _, err := newGroundworkUseCase(newFakeOutboxRepository(), provider, nil).Execute(context.Background(), SendMessageCommand{
		TenantID: "system", Channel: "email", Recipient: "a@b.ng", Content: "plain",
	}); err != nil || provider.contentType != "" {
		t.Fatalf("plain text must stay the default, got %q", provider.contentType)
	}
}

func TestSendMasksTheCodeInOutboxAndLog(t *testing.T) {
	repository := newFakeOutboxRepository()
	provider := &capturingProvider{}
	log := &recordingDeliveryLog{}
	message, err := newGroundworkUseCase(repository, provider, log).Execute(context.Background(), SendMessageCommand{
		TenantID: "system", Channel: "sms", Recipient: "+2348000000000", Content: "Your FleetPro code is 482913", OTP: "482913",
	})
	if err != nil {
		t.Fatal(err)
	}
	if provider.content != "Your FleetPro code is 482913" {
		t.Fatalf("provider must get the real code, got %q", provider.content)
	}
	stored := repository.data[message.ID]
	if strings.Contains(stored.Content, "482913") || !stored.Masked {
		t.Fatalf("outbox holds the code: %+v", stored)
	}
	if len(log.entries) != 1 || strings.Contains(log.entries[0].Content, "482913") || !strings.Contains(log.entries[0].Content, domain.OTPMask) {
		t.Fatalf("delivery log holds the code: %+v", log.entries)
	}
}

func TestRetryRefusesAMaskedMessage(t *testing.T) {
	message := failedSMS()
	message.Content = "Your code is " + domain.OTPMask
	message.Masked = true
	provider := &fakeMessageProvider{status: domain.StatusSent}
	if _, err := newRetryUseCaseFor(message, nil, provider).Execute(context.Background(), message.TenantID, message.ID); !errors.Is(err, ErrMessageNotRetryable) || provider.calls != 0 {
		t.Fatalf("a masked code must never be resent, err=%v calls=%d", err, provider.calls)
	}
}

func TestSendWithholdsALinkBodyFromOutboxAndLog(t *testing.T) {
	repository := newFakeOutboxRepository()
	provider := &capturingProvider{}
	log := &recordingDeliveryLog{}
	content := "Reset your password\n\n<a href=\"https://app/reset?token=s3cret\">Reset</a>"
	message, err := newGroundworkUseCase(repository, provider, log).Execute(context.Background(), SendMessageCommand{
		TenantID: "system", Channel: "email", Recipient: "a@b.co", Content: content, ContentType: "html", WithholdBody: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if provider.content != content {
		t.Fatalf("provider must get the real body, got %q", provider.content)
	}
	stored := repository.data[message.ID]
	if strings.Contains(stored.Content, "s3cret") || !strings.HasPrefix(stored.Content, "Reset your password") || !stored.Masked {
		t.Fatalf("outbox holds the link: %+v", stored)
	}
	if len(log.entries) != 1 || strings.Contains(log.entries[0].Content, "s3cret") {
		t.Fatalf("delivery log holds the link: %+v", log.entries)
	}
}
