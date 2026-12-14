package application

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/truckmoov/services-go/internal/notification/domain"
	"github.com/truckmoov/services-go/pkg/eventbus"
)

type instructionTextRecorder struct {
	mu         sync.Mutex
	commands   []SendMessageCommand
	err        error
	channelErr map[string]error
}

func (s *instructionTextRecorder) Execute(_ context.Context, command SendMessageCommand) (domain.OutboxMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.commands = append(s.commands, command)
	if err := s.channelErr[command.Channel]; err != nil {
		return domain.OutboxMessage{}, err
	}
	return domain.OutboxMessage{ProviderMessageID: "wamid.text-1", Status: domain.StatusSent}, s.err
}

func (s *instructionTextRecorder) on(channel string) []SendMessageCommand {
	var found []SendMessageCommand
	for _, command := range s.commands {
		if command.Channel == channel {
			found = append(found, command)
		}
	}
	return found
}

type instructionTemplateRecorder struct {
	commands []SendJobInstructionCommand
	err      error
}

func (s *instructionTemplateRecorder) Execute(ctx context.Context, command SendJobInstructionCommand) (domain.OutboxMessage, error) {
	if command.BeforeSend != nil {
		if err := command.BeforeSend(ctx); err != nil {
			return domain.OutboxMessage{}, err
		}
	}
	s.commands = append(s.commands, command)
	return domain.OutboxMessage{}, s.err
}

type instructionRecordCapture struct {
	records []JobInstructionTextRecord
	err     error
}

func (c *instructionRecordCapture) RecordJobInstructionText(_ context.Context, record JobInstructionTextRecord) error {
	c.records = append(c.records, record)
	return c.err
}

type stubConversationFinder struct {
	conversation domain.WhatsAppConversation
	found        bool
	err          error
}

func (s stubConversationFinder) FindConversationByTenantAndDriverPhone(context.Context, string, string) (domain.WhatsAppConversation, bool, error) {
	return s.conversation, s.found, s.err
}

type stubAccountFinder struct {
	found bool
	err   error
}

func (s stubAccountFinder) FindAccountByTenantID(context.Context, string) (domain.WhatsAppAccount, bool, error) {
	return domain.WhatsAppAccount{}, s.found, s.err
}

type stubDriverContacts struct {
	contact DriverContact
	found   bool
	err     error
}

func (s stubDriverContacts) DriverContact(context.Context, string, string) (DriverContact, bool, error) {
	return s.contact, s.found, s.err
}

type stubDriverLookup struct{ drivers []LinkedDriver }

func (s stubDriverLookup) DriversByPhone(context.Context, string) ([]LinkedDriver, error) {
	return s.drivers, nil
}

type instructionCharger struct {
	charges []UsageCharge
	err     error
}

func (c *instructionCharger) Charge(_ context.Context, charge UsageCharge) error {
	c.charges = append(c.charges, charge)
	return c.err
}

type instructionReporter struct{ reports []DriverInstructionReport }

func (r *instructionReporter) ReportDriverInstruction(_ context.Context, report DriverInstructionReport) error {
	r.reports = append(r.reports, report)
	return nil
}

type instructionHarness struct {
	text     *instructionTextRecorder
	template *instructionTemplateRecorder
	charger  *instructionCharger
	recorder *instructionRecordCapture
	reporter *instructionReporter
	claims   *fakeEventClaims
	conv     stubConversationFinder
	useCase  *ConsumeDriverJobInstructionUseCase
}

var instructionNow = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

func newInstructionHarness(contacts stubDriverContacts, conversation stubConversationFinder) *instructionHarness {
	h := &instructionHarness{
		text: &instructionTextRecorder{}, template: &instructionTemplateRecorder{}, charger: &instructionCharger{}, recorder: &instructionRecordCapture{},
		reporter: &instructionReporter{}, claims: newFakeEventClaims(), conv: conversation,
	}
	h.useCase = NewConsumeDriverJobInstructionUseCase(DriverJobInstructionDeps{
		Text: h.text, Template: h.template, Conversations: conversation, Recorder: h.recorder, Contacts: contacts,
		Drivers:  stubDriverLookup{drivers: []LinkedDriver{{DriverID: "driver-1", TenantID: "tenant-a", Name: "Chukwuma Okafor"}}},
		Charger:  h.charger,
		Reporter: h.reporter, Claims: h.claims, Clock: fixedNotificationClock{now: instructionNow},
		TemplateName: "job_assignment_v1", Language: "en", Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	return h
}

func instructionEvent(id string, overrides map[string]any) eventbus.EventEnvelope {
	data := map[string]any{
		"job_id": "job-1", "driver_id": "driver-1", "driver_phone": "+2348012345678",
		"job_reference": "TM-1", "pickup_location": "Apapa", "delivery_location": "Ikeja",
		"cargo_description": "Electronics", "priority": "high", "channel": "whatsapp",
		"message": "New job TM-1 assigned.",
	}
	for key, value := range overrides {
		data[key] = value
	}
	return eventbus.EventEnvelope{ID: id, Type: DriverJobInstructionEventType, TenantID: "tenant-a", Subject: "tm.tenant-a.driver.job.instruction", Data: data}
}

func openWindow() stubConversationFinder {
	expires := instructionNow.Add(3 * time.Hour)
	return stubConversationFinder{found: true, conversation: domain.WhatsAppConversation{WindowExpiresAt: &expires}}
}

func (h *instructionHarness) onlyReport(t *testing.T) DriverInstructionReport {
	t.Helper()
	if len(h.reporter.reports) != 1 {
		t.Fatalf("expected exactly one report, got %+v", h.reporter.reports)
	}
	return h.reporter.reports[0]
}

func TestDriverInstruction_InsideTheWindowSendsAPlainMessage(t *testing.T) {
	h := newInstructionHarness(stubDriverContacts{}, openWindow())

	if err := h.useCase.Handle(context.Background(), instructionEvent("evt-1", nil)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(h.text.commands) != 1 || len(h.template.commands) != 0 {
		t.Fatalf("expected one text and no template, got text=%d template=%d", len(h.text.commands), len(h.template.commands))
	}
	sent := h.text.commands[0]
	if sent.TenantID != "tenant-a" || sent.Recipient != "+2348012345678" || sent.Content != "New job TM-1 assigned." || sent.MessageID != "msg-evt-1" {
		t.Fatalf("unexpected text command %+v", sent)
	}
	if report := h.onlyReport(t); report.Outcome != InstructionOutcomeSent || report.JobID != "job-1" || report.DriverID != "driver-1" || report.TenantID != "tenant-a" {
		t.Fatalf("unexpected report %+v", report)
	}
	if len(h.charger.charges) != 0 {
		t.Fatal("the text path is charged by the message sender, not here")
	}
}

func TestDriverInstruction_TextSendIsRecordedAsAJobInstructionWithItsWamid(t *testing.T) {
	h := newInstructionHarness(stubDriverContacts{}, openWindow())

	_ = h.useCase.Handle(context.Background(), instructionEvent("evt-text", nil))

	if len(h.recorder.records) != 1 {
		t.Fatalf("expected one recorded instruction, got %+v", h.recorder.records)
	}
	record := h.recorder.records[0]
	if record.JobID != "job-1" || record.DriverID != "driver-1" || record.TenantID != "tenant-a" ||
		record.ProviderMessageID != "wamid.text-1" || record.Text != "New job TM-1 assigned." {
		t.Fatalf("unexpected record %+v", record)
	}
}

func TestDriverInstruction_FailedTextSendIsNotRecorded(t *testing.T) {
	h := newInstructionHarness(stubDriverContacts{}, openWindow())
	h.text.err = errors.New("provider down")

	_ = h.useCase.Handle(context.Background(), instructionEvent("evt-text-fail", nil))

	if len(h.recorder.records) != 0 {
		t.Fatalf("a send that never left must not be recorded: %+v", h.recorder.records)
	}
}

func TestDriverInstruction_OutsideTheWindowSendsTheTemplateAndChargesOnce(t *testing.T) {
	h := newInstructionHarness(stubDriverContacts{}, stubConversationFinder{})

	if err := h.useCase.Handle(context.Background(), instructionEvent("evt-2", nil)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(h.template.commands) != 1 || len(h.text.commands) != 0 {
		t.Fatalf("expected one template and no text, got template=%d text=%d", len(h.template.commands), len(h.text.commands))
	}
	sent := h.template.commands[0]
	if sent.TemplateName != "job_assignment_v1" || sent.DriverName != "Chukwuma Okafor" || sent.JobReference != "TM-1" ||
		sent.PickupLocation != "Apapa" || sent.DeliveryLocation != "Ikeja" || sent.CargoDescription != "Electronics" || sent.Priority != "high" || sent.Recipient != "+2348012345678" {
		t.Fatalf("unexpected template command %+v", sent)
	}
	if len(h.charger.charges) != 1 || h.charger.charges[0].TenantID != "tenant-a" || h.charger.charges[0].Channel != "whatsapp" || h.charger.charges[0].Reference != "msg-evt-2" {
		t.Fatalf("expected one whatsapp charge for the tenant, got %+v", h.charger.charges)
	}
	if h.onlyReport(t).Outcome != InstructionOutcomeSent {
		t.Fatalf("expected sent, got %+v", h.reporter.reports)
	}
}

func TestDriverInstruction_ExpiredWindowCountsAsOutside(t *testing.T) {
	expired := instructionNow.Add(-time.Minute)
	h := newInstructionHarness(stubDriverContacts{}, stubConversationFinder{found: true, conversation: domain.WhatsAppConversation{WindowExpiresAt: &expired}})

	_ = h.useCase.Handle(context.Background(), instructionEvent("evt-3", nil))

	if len(h.template.commands) != 1 || len(h.text.commands) != 0 {
		t.Fatalf("expected the template, got template=%d text=%d", len(h.template.commands), len(h.text.commands))
	}
}

func TestDriverInstruction_TenantWithoutItsOwnNumberStillSendsOnWhatsApp(t *testing.T) {
	h := newInstructionHarness(stubDriverContacts{}, stubConversationFinder{})

	_ = h.useCase.Handle(context.Background(), instructionEvent("evt-4", nil))

	if len(h.template.commands) != 1 {
		t.Fatalf("expected the template from the platform number, got %d", len(h.template.commands))
	}
	if report := h.onlyReport(t); report.Outcome != InstructionOutcomeSent || report.Channel != "whatsapp" {
		t.Fatalf("expected sent on whatsapp, got %+v", report)
	}
}

func TestDriverInstruction_PreferredSMSIsTriedFirstAndAlone(t *testing.T) {
	contact := DriverContact{Phone: "+2348012345678", SMSNumber: "+2348099999999", Email: "ada@example.com", PreferredChannel: "sms"}
	h := newInstructionHarness(stubDriverContacts{contact: contact, found: true}, openWindow())

	_ = h.useCase.Handle(context.Background(), instructionEvent("evt-sms", nil))

	if len(h.text.commands) != 1 || len(h.template.commands) != 0 {
		t.Fatalf("expected one send, got text=%+v template=%d", h.text.commands, len(h.template.commands))
	}
	sent := h.text.commands[0]
	if sent.Channel != "sms" || sent.Recipient != "+2348099999999" || sent.MessageID != "msg-evt-sms-sms" {
		t.Fatalf("unexpected sms command %+v", sent)
	}
	if report := h.onlyReport(t); report.Outcome != InstructionOutcomeSent || report.Channel != "sms" {
		t.Fatalf("expected sent on sms, got %+v", report)
	}
}

func TestDriverInstruction_FailedPreferredChannelFallsBackToEmailAndSMSTogether(t *testing.T) {
	contact := DriverContact{Phone: "+2348012345678", Email: "ada@example.com", PreferredChannel: "whatsapp"}
	h := newInstructionHarness(stubDriverContacts{contact: contact, found: true}, stubConversationFinder{})
	h.template.err = errors.New("job assignment template not found")

	if err := h.useCase.Handle(context.Background(), instructionEvent("evt-fb", nil)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	email, sms := h.text.on("email"), h.text.on("sms")
	if len(email) != 1 || len(sms) != 1 {
		t.Fatalf("expected one email and one sms, got %+v", h.text.commands)
	}
	if email[0].Recipient != "ada@example.com" || email[0].Content != "New job TM-1\n\nNew job TM-1 assigned." {
		t.Fatalf("unexpected email %+v", email[0])
	}
	if sms[0].Recipient != "+2348012345678" {
		t.Fatalf("unexpected sms %+v", sms[0])
	}
	reports := map[string]DriverInstructionReport{}
	for _, report := range h.reporter.reports {
		reports[report.Channel] = report
	}
	if len(h.reporter.reports) != 3 ||
		reports["whatsapp"].Outcome != InstructionOutcomeFailed || reports["whatsapp"].EventID != "evt-fb" ||
		reports["email"].Outcome != InstructionOutcomeSent || reports["email"].EventID != "evt-fb-email" ||
		reports["sms"].Outcome != InstructionOutcomeSent || reports["sms"].EventID != "evt-fb-sms" {
		t.Fatalf("expected every attempt reported under its own id, got %+v", h.reporter.reports)
	}
}

func TestDriverInstruction_FallbackFailuresAreReportedToo(t *testing.T) {
	contact := DriverContact{Phone: "+2348012345678", PreferredChannel: "email"}
	h := newInstructionHarness(stubDriverContacts{contact: contact, found: true}, openWindow())
	h.text.channelErr = map[string]error{"sms": ErrInsufficientFunds}

	_ = h.useCase.Handle(context.Background(), instructionEvent("evt-fbf", nil))

	if len(h.reporter.reports) != 2 {
		t.Fatalf("expected the email miss and the sms failure, got %+v", h.reporter.reports)
	}
	first, second := h.reporter.reports[0], h.reporter.reports[1]
	if first.Channel != "email" || first.Outcome != InstructionOutcomeNotSent {
		t.Fatalf("expected email not sent for lack of an address, got %+v", first)
	}
	if second.Channel != "sms" || second.Outcome != InstructionOutcomeFailed || second.Reason != "wallet balance is too low" {
		t.Fatalf("expected the sms failure with its reason, got %+v", second)
	}
	if len(h.text.on("whatsapp")) != 0 {
		t.Fatal("the fallback is email and sms only")
	}
}

func TestDriverInstruction_UnreachableFleetStillUsesThePhoneOnTheJob(t *testing.T) {
	h := newInstructionHarness(stubDriverContacts{err: errors.New("fleet down")}, openWindow())

	_ = h.useCase.Handle(context.Background(), instructionEvent("evt-nofleet", nil))

	if report := h.onlyReport(t); report.Outcome != InstructionOutcomeSent || report.Channel != "whatsapp" {
		t.Fatalf("expected whatsapp to the job's phone, got %+v", report)
	}
}

func TestDriverInstruction_MissingPhoneIsReportedNotSent(t *testing.T) {
	h := newInstructionHarness(stubDriverContacts{}, openWindow())

	_ = h.useCase.Handle(context.Background(), instructionEvent("evt-5", map[string]any{"driver_phone": ""}))

	if len(h.reporter.reports) != 3 {
		t.Fatalf("expected whatsapp, email and sms reported, got %+v", h.reporter.reports)
	}
	for _, report := range h.reporter.reports {
		if report.Outcome != InstructionOutcomeNotSent {
			t.Fatalf("expected not sent, got %+v", report)
		}
	}
	if len(h.text.commands)+len(h.template.commands) != 0 {
		t.Fatal("nothing may be sent without a phone number")
	}
}

func TestDriverInstruction_ProviderFailureIsRecordedAndAcknowledged(t *testing.T) {
	h := newInstructionHarness(stubDriverContacts{}, stubConversationFinder{})
	h.template.err = errors.New("job assignment template not found")

	if err := h.useCase.Handle(context.Background(), instructionEvent("evt-6", nil)); err != nil {
		t.Fatalf("a failed send is recorded, not retried: %v", err)
	}

	if report := h.reporter.reports[0]; report.Outcome != InstructionOutcomeFailed || report.Reason != "job assignment template not found" {
		t.Fatalf("expected failed with the reason, got %+v", report)
	}
}

func TestDriverInstruction_RefusedChargeIsReportedAsFailed(t *testing.T) {
	h := newInstructionHarness(stubDriverContacts{}, stubConversationFinder{})
	h.charger.err = ErrInsufficientFunds

	_ = h.useCase.Handle(context.Background(), instructionEvent("evt-7", nil))

	if report := h.reporter.reports[0]; report.Outcome != InstructionOutcomeFailed || report.Reason != "wallet balance is too low" {
		t.Fatalf("expected a wallet refusal, got %+v", report)
	}
	if len(h.template.commands) != 0 {
		t.Fatal("a refused charge must not send")
	}
}

func TestDriverInstruction_ReplayedEventSendsOnce(t *testing.T) {
	h := newInstructionHarness(stubDriverContacts{}, openWindow())

	_ = h.useCase.Handle(context.Background(), instructionEvent("evt-8", nil))
	_ = h.useCase.Handle(context.Background(), instructionEvent("evt-8", nil))

	if len(h.text.commands) != 1 || len(h.reporter.reports) != 1 {
		t.Fatalf("expected one send and one report, got text=%d reports=%d", len(h.text.commands), len(h.reporter.reports))
	}
}

func TestDriverInstruction_StorageFailureIsRetried(t *testing.T) {
	h := newInstructionHarness(stubDriverContacts{}, stubConversationFinder{err: errors.New("db down")})

	if err := h.useCase.Handle(context.Background(), instructionEvent("evt-9", nil)); err == nil {
		t.Fatal("expected the error to be returned so the event is redelivered")
	}
	if len(h.reporter.reports) != 0 {
		t.Fatal("nothing is reported until the outcome is known")
	}

	h.useCase.conversations = openWindow()
	if err := h.useCase.Handle(context.Background(), instructionEvent("evt-9", nil)); err != nil || len(h.text.commands) != 1 {
		t.Fatalf("expected the redelivery to send, got err=%v sent=%d", err, len(h.text.commands))
	}
}

func TestDriverInstruction_IgnoresOtherEventsAndIncompleteOnes(t *testing.T) {
	h := newInstructionHarness(stubDriverContacts{}, openWindow())

	other := instructionEvent("evt-10", nil)
	other.Type = "job.created"
	incomplete := instructionEvent("evt-11", map[string]any{"driver_id": ""})
	noID := instructionEvent("", nil)
	for _, envelope := range []eventbus.EventEnvelope{other, incomplete, noID} {
		if err := h.useCase.Handle(context.Background(), envelope); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	}

	if len(h.text.commands)+len(h.template.commands)+len(h.reporter.reports) != 0 {
		t.Fatal("nothing may be sent or reported for events that are not driver instructions")
	}
}

func TestDriverInstruction_UnknownDriverNameFallsBack(t *testing.T) {
	h := newInstructionHarness(stubDriverContacts{}, stubConversationFinder{})
	h.useCase.drivers = stubDriverLookup{drivers: []LinkedDriver{{DriverID: "driver-1", TenantID: "tenant-other", Name: "Someone Else"}}}

	_ = h.useCase.Handle(context.Background(), instructionEvent("evt-12", nil))

	if got := h.template.commands[0].DriverName; got != "Driver" {
		t.Fatalf("a driver of another tenant must not be used, got %q", got)
	}
}

func TestDriverInstruction_TextRecordUsesAnIdDerivedFromTheEvent(t *testing.T) {
	h := newInstructionHarness(stubDriverContacts{}, openWindow())

	_ = h.useCase.Handle(context.Background(), instructionEvent("evt-rec", nil))

	if len(h.recorder.records) != 1 || h.recorder.records[0].MessageID != "wam-evt-rec" {
		t.Fatalf("expected a record id derived from the event, got %+v", h.recorder.records)
	}
}

func TestDriverInstruction_RedeliveryAfterACrashSkipsTheSendAndRecordsAgain(t *testing.T) {
	h := newInstructionHarness(stubDriverContacts{}, openWindow())
	outbox := newFakeOutboxRepository()
	_ = outbox.Save(domain.OutboxMessage{ID: "msg-evt-crash", TenantID: "tenant-a", Channel: "whatsapp", Recipient: "+2348012345678", Status: domain.StatusSent, ProviderMessageID: "wamid.first"})
	h.useCase.outbox = outbox

	if err := h.useCase.Handle(context.Background(), instructionEvent("evt-crash", nil)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(h.text.commands) != 0 {
		t.Fatalf("a message already on the wire must not be sent again, got %d sends", len(h.text.commands))
	}
	if len(h.recorder.records) != 1 || h.recorder.records[0].ProviderMessageID != "wamid.first" || h.recorder.records[0].MessageID != "wam-evt-crash" {
		t.Fatalf("expected the earlier send to be recorded under the derived id, got %+v", h.recorder.records)
	}
	if h.onlyReport(t).Outcome != InstructionOutcomeSent {
		t.Fatalf("expected sent, got %+v", h.reporter.reports)
	}
}

func TestDriverInstruction_AFailedEarlierAttemptIsSentAgain(t *testing.T) {
	h := newInstructionHarness(stubDriverContacts{}, openWindow())
	outbox := newFakeOutboxRepository()
	_ = outbox.Save(domain.OutboxMessage{ID: "msg-evt-retry", TenantID: "tenant-a", Channel: "whatsapp", Recipient: "+2348012345678", Status: domain.StatusFailed})
	h.useCase.outbox = outbox

	_ = h.useCase.Handle(context.Background(), instructionEvent("evt-retry", nil))

	if len(h.text.commands) != 1 {
		t.Fatalf("an attempt that never left must be sent, got %d sends", len(h.text.commands))
	}
}

func TestDriverInstruction_OutboxOfAnotherTenantDoesNotSuppressTheSend(t *testing.T) {
	h := newInstructionHarness(stubDriverContacts{}, openWindow())
	outbox := newFakeOutboxRepository()
	_ = outbox.Save(domain.OutboxMessage{ID: "msg-evt-x", TenantID: "tenant-b", Channel: "whatsapp", Recipient: "+2348012345678", Status: domain.StatusSent, ProviderMessageID: "wamid.other"})
	h.useCase.outbox = outbox

	_ = h.useCase.Handle(context.Background(), instructionEvent("evt-x", nil))

	if len(h.text.commands) != 1 {
		t.Fatalf("another tenant's message must not count as sent, got %d sends", len(h.text.commands))
	}
}

func TestDriverInstruction_RecordFailureIsRetried(t *testing.T) {
	h := newInstructionHarness(stubDriverContacts{}, openWindow())
	h.recorder.err = errors.New("db down")

	if err := h.useCase.Handle(context.Background(), instructionEvent("evt-recfail", nil)); err == nil {
		t.Fatal("expected the error so the event is redelivered and recorded again")
	}
	if len(h.reporter.reports) != 0 {
		t.Fatal("nothing is reported until the instruction is recorded")
	}

	h.recorder.err = nil
	if err := h.useCase.Handle(context.Background(), instructionEvent("evt-recfail", nil)); err != nil {
		t.Fatalf("redelivery: %v", err)
	}
	if h.onlyReport(t).Outcome != InstructionOutcomeSent {
		t.Fatalf("expected sent after the redelivery, got %+v", h.reporter.reports)
	}
}

func TestDriverInstruction_TemplatePathCarriesStableIds(t *testing.T) {
	h := newInstructionHarness(stubDriverContacts{}, stubConversationFinder{})

	_ = h.useCase.Handle(context.Background(), instructionEvent("evt-tpl", nil))

	command := h.template.commands[0]
	if command.MessageID != "msg-evt-tpl" || command.ConversationMessageID != "wam-evt-tpl" {
		t.Fatalf("expected ids derived from the event, got %+v", command)
	}
	if h.onlyReport(t).EventID != "evt-tpl" {
		t.Fatalf("the report must carry the event id, got %+v", h.reporter.reports)
	}
}

func TestDriverInstruction_TemplateRecordFailureIsRetriedNotReportedFailed(t *testing.T) {
	h := newInstructionHarness(stubDriverContacts{}, stubConversationFinder{})
	h.template.err = &ConversationRecordError{Err: errors.New("db down")}

	if err := h.useCase.Handle(context.Background(), instructionEvent("evt-tplrec", nil)); err == nil {
		t.Fatal("expected the error so the event is redelivered")
	}
	if len(h.reporter.reports) != 0 {
		t.Fatalf("a template that left is not reported failed, got %+v", h.reporter.reports)
	}
}
