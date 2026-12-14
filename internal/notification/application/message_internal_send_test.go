package application

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/truckmoov/services-go/internal/notification/domain"
	"github.com/truckmoov/services-go/pkg/identity"
)

type scriptedProvider struct {
	calls   int
	content string
	err     error
}

func (p *scriptedProvider) Send(_ context.Context, _, _, _, content string) (string, error) {
	p.calls++
	p.content = content
	if p.err != nil {
		return domain.StatusFailed, p.err
	}
	return domain.StatusSent, nil
}

func newInternalSend(provider MessageProvider, claims EventClaimStore) (*InternalSendUseCase, *fakeOutboxRepository, *recordingDeliveryLog) {
	repository := newFakeOutboxRepository()
	log := &recordingDeliveryLog{}
	send := NewSendMessageUseCase(repository, provider, &fakeDeliveryPublisher{}, log, nil,
		fixedNotificationClock{now: time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)}, &sequenceIDs{}, "default")
	return NewInternalSendUseCase(send, claims, 0, nil), repository, log
}

type sequenceIDs struct{ n int }

func (s *sequenceIDs) New(prefix string) string {
	s.n++
	return prefix + "-" + strings.Repeat("x", s.n)
}

func smsCode(otp string) InternalSendCommand {
	return InternalSendCommand{Channel: "sms", To: "0803 123 4567", Body: "Your FleetPro code is " + otp, OTP: otp, DedupeKey: "app-1", NotificationType: "onboarding_code"}
}

func TestInternalSendSendsForTheSystemTenantAndMasksTheCode(t *testing.T) {
	provider := &scriptedProvider{}
	useCase, repository, log := newInternalSend(provider, newFakeEventClaims())

	result, err := useCase.Execute(context.Background(), smsCode("482913"))
	if err != nil || result.Status != domain.StatusSent || result.MessageID == "" {
		t.Fatalf("unexpected result %+v %v", result, err)
	}
	if provider.content != "Your FleetPro code is 482913" {
		t.Fatalf("provider must get the code, got %q", provider.content)
	}
	stored := repository.data[result.MessageID]
	if stored.TenantID != identity.SystemTenantID || strings.Contains(stored.Content, "482913") {
		t.Fatalf("unexpected outbox row %+v", stored)
	}
	if len(log.entries) != 1 || strings.Contains(log.entries[0].Content, "482913") || log.entries[0].NotificationType != "onboarding_code" {
		t.Fatalf("unexpected log %+v", log.entries)
	}
}

func TestInternalSendSuppressesTheSameCodeInsideTheWindow(t *testing.T) {
	provider := &scriptedProvider{}
	useCase, _, _ := newInternalSend(provider, newFakeEventClaims())

	if _, err := useCase.Execute(context.Background(), smsCode("482913")); err != nil {
		t.Fatal(err)
	}
	repeat := smsCode("482913")
	repeat.To = "+234 803 123 4567"
	result, err := useCase.Execute(context.Background(), repeat)
	if err != nil || result.Status != StatusSuppressed || provider.calls != 1 {
		t.Fatalf("expected the repeat suppressed, got %+v err=%v calls=%d", result, err, provider.calls)
	}

	if _, err := useCase.Execute(context.Background(), smsCode("111222")); err != nil || provider.calls != 2 {
		t.Fatalf("a new code must go out, calls=%d err=%v", provider.calls, err)
	}
	other := smsCode("482913")
	other.DedupeKey = "app-2"
	if _, err := useCase.Execute(context.Background(), other); err != nil || provider.calls != 3 {
		t.Fatalf("another application sharing the phone must get its code, calls=%d err=%v", provider.calls, err)
	}
}

func TestInternalSendReleasesTheSlotWhenTheProviderFails(t *testing.T) {
	provider := &scriptedProvider{err: errors.New("dotgo down")}
	claims := newFakeEventClaims()
	useCase, _, _ := newInternalSend(provider, claims)

	if _, err := useCase.Execute(context.Background(), smsCode("482913")); err == nil {
		t.Fatal("expected the provider error")
	}
	if len(claims.held) != 0 {
		t.Fatalf("slot kept after a failed send: %v", claims.held)
	}
	provider.err = nil
	if result, err := useCase.Execute(context.Background(), smsCode("482913")); err != nil || result.Status != domain.StatusSent {
		t.Fatalf("retry blocked: %+v %v", result, err)
	}
}

func TestInternalSendKeepsNotConfiguredDistinct(t *testing.T) {
	useCase, _, _ := newInternalSend(&scriptedProvider{err: domain.NotConfigured("sms provider is not configured")}, nil)
	if _, err := useCase.Execute(context.Background(), smsCode("482913")); !errors.Is(err, domain.ErrProviderNotConfigured) {
		t.Fatalf("expected not configured, got %v", err)
	}
}

func TestInternalSendBuildsEmailWithSubject(t *testing.T) {
	provider := &capturingProvider{}
	useCase, _, _ := newInternalSend(provider, nil)
	if _, err := useCase.Execute(context.Background(), InternalSendCommand{
		Channel: "email", To: "a@b.ng", Subject: "Your code", Body: "<p>123456</p>", ContentType: "html", OTP: "123456",
	}); err != nil {
		t.Fatal(err)
	}
	if provider.content != "Your code\n\n<p>123456</p>" || provider.contentType != domain.ContentTypeHTML {
		t.Fatalf("unexpected email %q %q", provider.content, provider.contentType)
	}
}

func TestInternalSendRejectsBadInput(t *testing.T) {
	useCase, _, _ := newInternalSend(&scriptedProvider{}, nil)
	for _, command := range []InternalSendCommand{
		{Channel: "whatsapp", To: "x", Body: "y"},
		{Channel: "sms", Body: "y"},
		{Channel: "email", To: "a@b.ng"},
	} {
		if _, err := useCase.Execute(context.Background(), command); !errors.Is(err, ErrInvalidInternalSend) {
			t.Fatalf("%+v: expected invalid, got %v", command, err)
		}
	}
}

func TestOTPDedupKeyShape(t *testing.T) {
	key := OTPDedupKey("app-1", "sms", "0803 123 4567", "482913")
	if !strings.HasPrefix(key, "otp:dedup:app-1:2348031234567:") || len(strings.TrimPrefix(key, "otp:dedup:app-1:2348031234567:")) != 16 {
		t.Fatalf("unexpected key %q", key)
	}
	if strings.Contains(key, "482913") {
		t.Fatal("the key must not hold the code")
	}
	if got := OTPDedupKey("", "email", " A@B.ng ", "1"); !strings.HasPrefix(got, "otp:dedup:a@b.ng:") {
		t.Fatalf("unexpected email key %q", got)
	}
}
