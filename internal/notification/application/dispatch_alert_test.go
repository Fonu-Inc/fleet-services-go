package application

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/truckmoov/services-go/internal/notification/domain"
	"github.com/truckmoov/services-go/pkg/eventbus"
)

type stubAlertSettings struct {
	setting *AlertSetting
	err     error
	calls   int
}

func (s *stubAlertSettings) ForAlertType(context.Context, string) (*AlertSetting, error) {
	s.calls++
	return s.setting, s.err
}

type recordingInbox struct {
	alerts []AdminInboxAlert
}

func (r *recordingInbox) Record(_ context.Context, alert AdminInboxAlert) error {
	r.alerts = append(r.alerts, alert)
	return nil
}

func alertHarness(setting *AlertSetting, err error) (*DispatchAlertUseCase, *fakeMessageProvider, *recordingCharger) {
	useCase, provider, charger, _ := alertHarnessWithInbox(setting, err)
	return useCase, provider, charger
}

func alertHarnessWithInbox(setting *AlertSetting, err error) (*DispatchAlertUseCase, *fakeMessageProvider, *recordingCharger, *recordingInbox) {
	provider := &fakeMessageProvider{status: domain.StatusSent}
	charger := &recordingCharger{}
	send := NewSendMessageUseCase(
		newFakeOutboxRepository(),
		provider,
		&fakeDeliveryPublisher{},
		nil,
		charger,
		fixedNotificationClock{now: time.Date(2026, 8, 25, 10, 0, 0, 0, time.UTC)},
		fixedNotificationIDGenerator{id: "1"},
		"system",
	)
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	inbox := &recordingInbox{}
	return NewDispatchAlertUseCase(&stubAlertSettings{setting: setting, err: err}, send, inbox, newFakeEventClaims(), logger), provider, charger, inbox
}

func TestInAppOnlyAlertIsRecordedOnceWithoutRecipients(t *testing.T) {
	setting := enabled()
	setting.Recipients = nil
	setting.Channels = []string{InAppChannel}
	useCase, provider, _, inbox := alertHarnessWithInbox(setting, nil)

	if err := useCase.Handle(context.Background(), alertEvent("critical")); err != nil {
		t.Fatalf("dispatch failed: %v", err)
	}
	if len(inbox.alerts) != 1 || inbox.alerts[0].EventID != "evt-alert-1" || inbox.alerts[0].Title != "Suspicious sign-in" {
		t.Fatalf("expected one in-app alert, got %+v", inbox.alerts)
	}
	if provider.calls != 0 {
		t.Fatalf("in-app produced %d message sends", provider.calls)
	}
}

func TestInAppIsRecordedOnceAlongsideOtherChannels(t *testing.T) {
	setting := enabled()
	setting.Recipients = []string{"a@truckmoov.com", "b@truckmoov.com"}
	setting.Channels = []string{"email", InAppChannel}
	useCase, provider, _, inbox := alertHarnessWithInbox(setting, nil)

	if err := useCase.Handle(context.Background(), alertEvent("critical")); err != nil {
		t.Fatalf("dispatch failed: %v", err)
	}
	if len(inbox.alerts) != 1 {
		t.Fatalf("expected one in-app alert for two recipients, got %d", len(inbox.alerts))
	}
	if provider.calls != 2 {
		t.Fatalf("expected 2 email sends, got %d", provider.calls)
	}
}

func alertEvent(severity string) eventbus.EventEnvelope {
	return eventbus.EventEnvelope{
		ID:       "evt-alert-1",
		TenantID: "system",
		Data: map[string]any{
			"alert_type": "security_alerts",
			"severity":   severity,
			"subject":    "Suspicious sign-in",
			"body":       "Ten failed attempts in a minute.",
		},
	}
}

func enabled() *AlertSetting {
	return &AlertSetting{
		AlertType:   "security_alerts",
		Enabled:     true,
		Channels:    []string{"email"},
		Recipients:  []string{"sec@truckmoov.com"},
		MinSeverity: "high",
	}
}

func TestAlertReachesEachRecipientOnTheChannelsThatFitIt(t *testing.T) {
	setting := enabled()
	setting.Recipients = []string{"a@truckmoov.com", "b@truckmoov.com", "+2348000000000"}
	setting.Channels = []string{"email", "sms"}
	useCase, provider, _ := alertHarness(setting, nil)

	if err := useCase.Handle(context.Background(), alertEvent("critical")); err != nil {
		t.Fatalf("dispatch failed: %v", err)
	}

	if provider.calls != 3 {
		t.Fatalf("expected 3 sends, got %d", provider.calls)
	}
}

func TestAlertBelowMinimumSeverityIsNotSent(t *testing.T) {
	useCase, provider, _ := alertHarness(enabled(), nil)

	if err := useCase.Handle(context.Background(), alertEvent("low")); err != nil {
		t.Fatalf("dispatch failed: %v", err)
	}
	if provider.calls != 0 {
		t.Fatalf("a low alert was sent against a high minimum")
	}
}

func TestDisabledAlertIsNotSent(t *testing.T) {
	setting := enabled()
	setting.Enabled = false
	useCase, provider, _ := alertHarness(setting, nil)

	if err := useCase.Handle(context.Background(), alertEvent("critical")); err != nil {
		t.Fatalf("dispatch failed: %v", err)
	}
	if provider.calls != 0 {
		t.Fatalf("a disabled alert was sent")
	}
}

func TestAlertWithNoRecipientsIsNotSent(t *testing.T) {
	setting := enabled()
	setting.Recipients = nil
	useCase, provider, _ := alertHarness(setting, nil)

	if err := useCase.Handle(context.Background(), alertEvent("critical")); err != nil {
		t.Fatalf("dispatch failed: %v", err)
	}
	if provider.calls != 0 {
		t.Fatalf("an alert with no recipients produced a send")
	}
}

func TestUnconfiguredAlertTypeIsNotSent(t *testing.T) {
	useCase, provider, _ := alertHarness(nil, nil)

	if err := useCase.Handle(context.Background(), alertEvent("critical")); err != nil {
		t.Fatalf("dispatch failed: %v", err)
	}
	if provider.calls != 0 {
		t.Fatalf("an unconfigured alert produced a send")
	}
}

func TestUnreadableSettingsAreRetriedNotDropped(t *testing.T) {
	useCase, provider, _ := alertHarness(nil, errors.New("auth down"))

	err := useCase.Handle(context.Background(), alertEvent("critical"))

	if err == nil {
		t.Fatalf("expected an error so the event is redelivered")
	}
	if provider.calls != 0 {
		t.Fatalf("sent despite unreadable settings")
	}
}

func TestUnknownSeveritySuppressesRatherThanPages(t *testing.T) {
	useCase, provider, _ := alertHarness(enabled(), nil)

	if err := useCase.Handle(context.Background(), alertEvent("catastrophic")); err != nil {
		t.Fatalf("dispatch failed: %v", err)
	}
	if provider.calls != 0 {
		t.Fatalf("an unrecognised severity paged everyone")
	}
}

func TestAlertIsNotChargedToATenant(t *testing.T) {
	useCase, _, charger := alertHarness(enabled(), nil)

	if err := useCase.Handle(context.Background(), alertEvent("critical")); err != nil {
		t.Fatalf("dispatch failed: %v", err)
	}

	if len(charger.charges) != 0 {
		t.Fatalf("a platform alert was charged to a tenant: %+v", charger.charges)
	}
}

func TestMalformedAlertIsIgnoredNotRetried(t *testing.T) {
	useCase, provider, _ := alertHarness(enabled(), nil)

	err := useCase.Handle(context.Background(), eventbus.EventEnvelope{
		TenantID: "system",
		Data:     map[string]any{"severity": "critical"},
	})

	if err != nil {
		t.Fatalf("a malformed alert should not be retried for ever: %v", err)
	}
	if provider.calls != 0 {
		t.Fatalf("sent a malformed alert")
	}
}

func TestUnknownAlertTypeIsRefused(t *testing.T) {
	for _, alertType := range []string{
		"../../../auth/internal/storage",
		"security_alerts/../charge",
		"",
		"SECURITY_ALERTS",
		"security alerts",
	} {
		if IsKnownAlertType(alertType) {
			t.Fatalf("%q was accepted as an alert type", alertType)
		}
	}
}

func TestKnownAlertTypesAreAccepted(t *testing.T) {
	for _, alertType := range []string{
		"new_tenant_signup", "system_errors", "billing_alerts", "security_alerts", "installation_issues", "device_approvals",
	} {
		if !IsKnownAlertType(alertType) {
			t.Fatalf("%q should be a known alert type", alertType)
		}
	}
}

func TestTraversingAlertTypeIsNotDispatched(t *testing.T) {
	useCase, provider, _ := alertHarness(enabled(), nil)

	err := useCase.Handle(context.Background(), eventbus.EventEnvelope{
		TenantID: "system",
		Data: map[string]any{
			"alert_type": "../../../auth/internal/usage/charge",
			"severity":   "critical",
			"subject":    "forged",
		},
	})

	if err != nil {
		t.Fatalf("an unknown type should not be retried for ever: %v", err)
	}
	if provider.calls != 0 {
		t.Fatalf("dispatched an alert with a traversing type")
	}
}

func TestAlertClaimingAnotherTenantIsRefused(t *testing.T) {
	useCase, provider, _ := alertHarness(enabled(), nil)

	err := useCase.Handle(context.Background(), eventbus.EventEnvelope{
		TenantID: "victim-tenant",
		Data: map[string]any{
			"alert_type": "security_alerts",
			"severity":   "critical",
			"subject":    "forged",
		},
	})

	if err != nil {
		t.Fatalf("a wrong-tenant alert should not be retried: %v", err)
	}
	if provider.calls != 0 {
		t.Fatalf("dispatched an alert claiming another tenant")
	}
}

func TestAlertIsAlwaysSentAsTheSystemTenant(t *testing.T) {
	setting := enabled()
	setting.Channels = []string{"sms"}
	setting.Recipients = []string{"+2348000000000"}
	useCase, provider, charger := alertHarness(setting, nil)

	if err := useCase.Handle(context.Background(), alertEvent("critical")); err != nil {
		t.Fatalf("dispatch failed: %v", err)
	}

	if provider.calls != 1 {
		t.Fatalf("expected one send, got %d", provider.calls)
	}
	if len(charger.charges) != 0 {
		t.Fatalf("a platform alert debited a wallet: %+v", charger.charges)
	}
}
