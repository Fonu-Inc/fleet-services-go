package infrastructure

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/truckmoov/services-go/internal/notification/domain"
)

type dotgoRequest struct {
	path, auth string
	body       map[string]any
}

func dotgoServer(t *testing.T, status int, captured *dotgoRequest) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		captured.path = r.URL.Path
		captured.auth = r.Header.Get("Authorization")
		_ = json.Unmarshal(raw, &captured.body)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"error":"nope"}`))
	}))
	t.Cleanup(server.Close)
	return server
}

func testDotgoProvider(baseURL string) *DotgoSMSMessageProvider {
	provider := NewDotgoSMSMessageProvider(DotgoSMSConfig{
		BaseURL: baseURL + "/", AccountID: "acct 1", APIToken: "test-token",
		CallbackURL: "https://notify.example.test/notify/sms/webhook", WebhookSecret: "hook",
	}, nil)
	provider.requestID = func() (string, error) { return "123456789012", nil }
	return provider
}

func TestDotgoSendsTheTransactionalRequest(t *testing.T) {
	var captured dotgoRequest
	server := dotgoServer(t, http.StatusAccepted, &captured)

	result, err := testDotgoProvider(server.URL).SendTracked(context.Background(), "tenant-a", "sms", "0803 123 4567", "Hello")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Status != domain.StatusSent || result.ProviderMessageID != "123456789012" {
		t.Fatalf("unexpected result %+v", result)
	}
	if captured.path != "/api/v1/Accounts/acct 1/Messages" || captured.auth != "test-token" {
		t.Fatalf("unexpected request path=%q auth=%q", captured.path, captured.auth)
	}
	if captured.body["id"] != "123456789012" || captured.body["body"] != "Hello" || captured.body["sender_mask"] != "FONU" {
		t.Fatalf("unexpected body %+v", captured.body)
	}
	to, _ := captured.body["to"].([]any)
	if len(to) != 1 || to[0] != "2348031234567" {
		t.Fatalf("unexpected recipient %v", captured.body["to"])
	}
	if captured.body["callback_url"] != "https://notify.example.test/notify/sms/webhook?token=hook" {
		t.Fatalf("unexpected callback %v", captured.body["callback_url"])
	}
}

func TestDotgoReportsProviderFailure(t *testing.T) {
	var captured dotgoRequest
	server := dotgoServer(t, http.StatusUnauthorized, &captured)
	result, err := testDotgoProvider(server.URL).SendTracked(context.Background(), "tenant-a", "sms", "2348031234567", "Hello")
	if err == nil || result.Status != domain.StatusFailed || !strings.Contains(err.Error(), "401") {
		t.Fatalf("expected a 401 failure, got %+v %v", result, err)
	}
}

func TestDotgoRefusesWhenUnconfigured(t *testing.T) {
	_, err := NewDotgoSMSMessageProvider(DotgoSMSConfig{BaseURL: "https://dotgo.example.test"}, nil).
		SendTracked(context.Background(), "tenant-a", "sms", "2348031234567", "Hello")
	if err == nil || !strings.Contains(err.Error(), "DOTGO_TRANSACTIONAL_ACCOUNT_ID") || !strings.Contains(err.Error(), "DOTGO_TRANSACTIONAL_API_TOKEN") {
		t.Fatalf("expected missing settings named, got %v", err)
	}
}

func TestDotgoOmitsCallbackWithoutSecret(t *testing.T) {
	if got := dotgoCallbackURL("https://notify.example.test/hook", ""); got != "" {
		t.Fatalf("expected no callback, got %q", got)
	}
	if got := dotgoCallbackURL("ftp://notify.example.test/hook", "s"); got != "" {
		t.Fatalf("expected no callback for a non-http url, got %q", got)
	}
}

func TestNormalizeDotgoRecipient(t *testing.T) {
	cases := map[string]string{
		"0803 123 4567":   "2348031234567",
		"+234 803 123 45": "23480312345",
		"8031234567":      "2348031234567",
		"2348031234567":   "2348031234567",
	}
	for input, want := range cases {
		if got := NormalizeDotgoRecipient(input); got != want {
			t.Errorf("NormalizeDotgoRecipient(%q) = %q, want %q", input, got, want)
		}
	}
	id, err := dotgoRequestID()
	if err != nil || len(id) != 12 || strings.Trim(id, "0123456789") != "" {
		t.Fatalf("unexpected request id %q %v", id, err)
	}
}

type recordedUsage struct {
	usage    []domain.MessageUsageRecorded
	outcomes []domain.MessageUsageOutcome
}

func (r *recordedUsage) PublishMessageUsage(_ context.Context, usage domain.MessageUsageRecorded) error {
	r.usage = append(r.usage, usage)
	return nil
}

func (r *recordedUsage) PublishMessageOutcome(_ context.Context, outcome domain.MessageUsageOutcome) error {
	r.outcomes = append(r.outcomes, outcome)
	return nil
}

func TestDotgoRecordsUsageWithPartsNetworkAndResponseID(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"data":{"message_id":"dg-77"}}`))
	}))
	t.Cleanup(server.Close)
	recorded := &recordedUsage{}
	provider := testDotgoProvider(server.URL).WithUsagePublisher(recorded)

	ctx := domain.WithMessageUsage(context.Background(), domain.MessageUsage{Purpose: "onboarding_verification_code", SubjectType: "application", SubjectID: "app-1", MessageID: "msg-1"})
	result, err := provider.SendTracked(ctx, "system", "sms", "08031234567", strings.Repeat("a", 161))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.ProviderMessageID != "123456789012" || result.ProviderResponseID != "dg-77" || result.Parts != 2 {
		t.Fatalf("unexpected result %+v", result)
	}
	if len(recorded.usage) != 1 {
		t.Fatalf("expected one usage record, got %d", len(recorded.usage))
	}
	got := recorded.usage[0]
	if got.Reference != "123456789012" || got.Parts != 2 || got.RecipientNetwork != "mtn" || got.Outcome != domain.SMSOutcomeAccepted ||
		got.Purpose != "onboarding_verification_code" || got.SubjectID != "app-1" || got.TenantID != "system" || got.MessageID != "msg-1" {
		t.Fatalf("unexpected usage %+v", got)
	}
}

func TestDotgoRecordsRejectedUsage(t *testing.T) {
	var captured dotgoRequest
	server := dotgoServer(t, http.StatusBadRequest, &captured)
	recorded := &recordedUsage{}
	_, err := testDotgoProvider(server.URL).WithUsagePublisher(recorded).SendTracked(context.Background(), "tenant-a", "sms", "08051234567", "Hi")
	if err == nil || len(recorded.usage) != 1 || recorded.usage[0].Outcome != domain.SMSOutcomeRejected || recorded.usage[0].Purpose != domain.NotificationTypeGeneric {
		t.Fatalf("expected a rejected usage record, got %+v %v", recorded.usage, err)
	}
}

func TestDotgoResponseID(t *testing.T) {
	cases := map[string]string{
		`{"message_id":"a1"}`:      "a1",
		`{"id":123456789012345}`:   "123456789012345",
		`{"data":[{"sid":"s-1"}]}`: "s-1",
		`[{"messageId":"m-1"}]`:    "m-1",
		`{"status":"queued"}`:      "",
		`not json`:                 "",
	}
	for body, want := range cases {
		if got := dotgoResponseID([]byte(body)); got != want {
			t.Errorf("dotgoResponseID(%s) = %q, want %q", body, got, want)
		}
	}
}

func TestWhatsAppAndEmailRecordAcceptedSendsOnly(t *testing.T) {
	status := http.StatusOK
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"messages":[{"id":"wamid.1"}]}`))
	}))
	t.Cleanup(server.Close)
	recorded := &recordedUsage{}
	whatsApp := NewMetaWhatsAppMessageProvider(server.URL, nil, nil, "phone-1", "token").WithUsagePublisher(recorded)
	ctx := domain.WithMessageUsage(context.Background(), domain.MessageUsage{Purpose: "job_assignment", TenantID: "tenant-a", MessageID: "msg-1", ActorID: "user-1"})
	template := domain.WhatsAppTemplateMessageRequest{TenantID: "system", Recipient: "2348031234567", Name: "job_offer"}
	if _, err := whatsApp.SendTemplate(ctx, template); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	status = http.StatusBadRequest
	if _, err := whatsApp.SendTemplate(ctx, template); err == nil {
		t.Fatal("expected Meta's refusal")
	}
	email := NewSMTPEmailMessageProviderWithSender("smtp.test", 587, "", "", "from@example.com", "", acceptingSMTP{}).WithUsagePublisher(recorded)
	if _, err := email.Send(context.Background(), "tenant-b", "email", "to@example.com", "Subject\n\nBody"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(recorded.usage) != 2 {
		t.Fatalf("expected one record per accepted send, got %+v", recorded.usage)
	}
	sent := recorded.usage[0]
	if sent.Channel != "whatsapp" || sent.Provider != "meta" || sent.Reference != "wamid.1" || sent.TenantID != "tenant-a" || sent.MessageType != "template" ||
		sent.TemplateName != "job_offer" || sent.ActorID != "user-1" || sent.MessageID != "msg-1" || sent.Parts != 1 {
		t.Fatalf("unexpected whatsapp usage %+v", sent)
	}
	if mailed := recorded.usage[1]; mailed.Channel != "email" || mailed.TenantID != "tenant-b" || mailed.Parts != 1 {
		t.Fatalf("unexpected email usage %+v", mailed)
	}
}

type acceptingSMTP struct{}

func (acceptingSMTP) Send(context.Context, string, []string, []byte) error { return nil }
