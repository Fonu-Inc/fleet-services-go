package application

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/truckmoov/services-go/internal/notification/domain"
	"github.com/truckmoov/services-go/pkg/eventbus"
	"github.com/truckmoov/services-go/pkg/identity"
)

const (
	DriverJobInstructionEventType = "driver.job.instruction"

	InstructionOutcomeSent    = "sent"
	InstructionOutcomeFailed  = "failed"
	InstructionOutcomeNotSent = "not_sent"

	defaultInstructionDriverName = "Driver"

	instructionChannelWhatsApp = "whatsapp"
	instructionChannelSMS      = "sms"
	instructionChannelEmail    = "email"
)

// DriverContact is how fleet says a driver can be reached.
type DriverContact struct {
	Phone            string
	WhatsAppNumber   string
	SMSNumber        string
	Email            string
	PreferredChannel string
}

type DriverContactLookup interface {
	DriverContact(ctx context.Context, tenantID, driverID string) (DriverContact, bool, error)
}

// DriverInstructionReport is what happened to one driver instruction.
type DriverInstructionReport struct {
	TenantID string
	JobID    string
	EventID  string
	DriverID string
	Outcome  string
	Channel  string
	Reason   string
}

// DriverInstructionReporter tells dispatch what happened, so the job timeline
// only ever says what is true.
type DriverInstructionReporter interface {
	ReportDriverInstruction(ctx context.Context, report DriverInstructionReport) error
}

type instructionTemplateSender interface {
	Execute(ctx context.Context, command SendJobInstructionCommand) (domain.OutboxMessage, error)
}

type instructionTextSender interface {
	Execute(ctx context.Context, command SendMessageCommand) (domain.OutboxMessage, error)
}

type instructionConversationFinder interface {
	FindConversationByTenantAndDriverPhone(ctx context.Context, tenantID, driverPhone string) (domain.WhatsAppConversation, bool, error)
}

type instructionOutboxFinder interface {
	FindByTenantAndID(tenantID, id string) (domain.OutboxMessage, bool)
}

type instructionAccountFinder interface {
	FindAccountByTenantID(ctx context.Context, tenantID string) (domain.WhatsAppAccount, bool, error)
}

type ConsumeDriverJobInstructionUseCase struct {
	text          instructionTextSender
	template      instructionTemplateSender
	conversations instructionConversationFinder
	recorder      instructionConversationRecorder
	contacts      DriverContactLookup
	outbox        instructionOutboxFinder
	drivers       DriverLookup
	charger       UsageCharger
	reporter      DriverInstructionReporter
	claims        EventClaimStore
	clock         Clock
	templateName  string
	language      string
	log           *slog.Logger
}

type DriverJobInstructionDeps struct {
	Text          instructionTextSender
	Template      instructionTemplateSender
	Conversations instructionConversationFinder
	Recorder      instructionConversationRecorder
	Contacts      DriverContactLookup
	Outbox        instructionOutboxFinder
	Drivers       DriverLookup
	Charger       UsageCharger
	Reporter      DriverInstructionReporter
	Claims        EventClaimStore
	Clock         Clock
	TemplateName  string
	Language      string
	Log           *slog.Logger
}

func NewConsumeDriverJobInstructionUseCase(deps DriverJobInstructionDeps) *ConsumeDriverJobInstructionUseCase {
	return &ConsumeDriverJobInstructionUseCase{
		text:          deps.Text,
		template:      deps.Template,
		conversations: deps.Conversations,
		recorder:      deps.Recorder,
		contacts:      deps.Contacts,
		outbox:        deps.Outbox,
		drivers:       deps.Drivers,
		charger:       deps.Charger,
		reporter:      deps.Reporter,
		claims:        deps.Claims,
		clock:         deps.Clock,
		templateName:  strings.TrimSpace(deps.TemplateName),
		language:      strings.TrimSpace(deps.Language),
		log:           deps.Log,
	}
}

type driverInstruction struct {
	tenantID, eventID                  string
	jobID, driverID, phone             string
	reference, pickup, delivery, cargo string
	priority, message                  string
}

func parseDriverInstruction(envelope eventbus.EventEnvelope) driverInstruction {
	return driverInstruction{
		tenantID:  envelope.TenantID,
		eventID:   envelope.ID,
		jobID:     strings.TrimSpace(dataText(envelope.Data, "job_id")),
		driverID:  strings.TrimSpace(dataText(envelope.Data, "driver_id")),
		phone:     strings.TrimSpace(dataText(envelope.Data, "driver_phone")),
		reference: strings.TrimSpace(dataText(envelope.Data, "job_reference")),
		pickup:    strings.TrimSpace(dataText(envelope.Data, "pickup_location")),
		delivery:  strings.TrimSpace(dataText(envelope.Data, "delivery_location")),
		cargo:     strings.TrimSpace(dataText(envelope.Data, "cargo_description")),
		priority:  strings.TrimSpace(dataText(envelope.Data, "priority")),
		message:   strings.TrimSpace(dataText(envelope.Data, "message")),
	}
}

// Handle messages the driver a job was just assigned to. The event must have
// passed bus signature verification before it gets here. A send that cannot
// succeed is reported to dispatch and acknowledged; only an infrastructure
// error that a redelivery could fix is returned.
func (u *ConsumeDriverJobInstructionUseCase) Handle(ctx context.Context, envelope eventbus.EventEnvelope) error {
	if envelope.Type != DriverJobInstructionEventType || envelope.ID == "" || strings.TrimSpace(envelope.TenantID) == "" {
		u.log.Warn("driver_instruction_invalid", "subject", envelope.Subject, "event", envelope.ID)
		return nil
	}
	instruction := parseDriverInstruction(envelope)
	if instruction.jobID == "" || instruction.driverID == "" {
		u.log.Warn("driver_instruction_invalid", "tenant", envelope.TenantID, "event", envelope.ID)
		return nil
	}

	claimed, err := u.claims.Claim(ctx, "driver_instruction|"+envelope.ID, eventClaimTTL)
	if err != nil {
		return fmt.Errorf("claim driver instruction %s: %w", envelope.ID, err)
	}
	if !claimed {
		return nil
	}

	attempts, err := u.deliver(ctx, instruction)
	if err != nil {
		_ = u.claims.Release(ctx, "driver_instruction|"+envelope.ID)
		return err
	}
	for i, attempt := range attempts {
		u.report(ctx, instruction, attempt, i > 0)
	}
	return nil
}

type instructionResult struct{ channel, outcome, reason string }

// deliver tries the driver's preferred channel first. When that does not
// reach them, email and SMS go out together; every miss is logged and reported.
func (u *ConsumeDriverJobInstructionUseCase) deliver(ctx context.Context, instruction driverInstruction) ([]instructionResult, error) {
	contact := u.contactFor(ctx, instruction)
	preferred := preferredInstructionChannel(contact.PreferredChannel)
	first, err := u.sendOn(ctx, preferred, instruction, contact)
	if err != nil {
		return nil, err
	}
	results := []instructionResult{first}
	if first.outcome == InstructionOutcomeSent {
		return results, nil
	}
	u.logMiss(instruction, first)

	var fallbacks []string
	for _, channel := range []string{instructionChannelEmail, instructionChannelSMS} {
		if channel != preferred {
			fallbacks = append(fallbacks, channel)
		}
	}
	sent := make([]instructionResult, len(fallbacks))
	var wg sync.WaitGroup
	for i, channel := range fallbacks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sent[i], _ = u.sendOn(ctx, channel, instruction, contact)
		}()
	}
	wg.Wait()
	for _, result := range sent {
		if result.outcome != InstructionOutcomeSent {
			u.logMiss(instruction, result)
		}
	}
	return append(results, sent...), nil
}

// contactFor reads the driver's channels from fleet. If fleet cannot answer,
// the phone on the job is still used, on WhatsApp.
func (u *ConsumeDriverJobInstructionUseCase) contactFor(ctx context.Context, instruction driverInstruction) DriverContact {
	contact := DriverContact{Phone: instruction.phone}
	if u.contacts == nil {
		return contact
	}
	found, ok, err := u.contacts.DriverContact(ctx, instruction.tenantID, instruction.driverID)
	if err != nil {
		u.log.Warn("driver_contact_lookup_failed", "tenant", instruction.tenantID, "job", instruction.jobID, "driver", instruction.driverID, "error", err)
		return contact
	}
	if !ok {
		return contact
	}
	found.Phone = firstNonEmpty(found.Phone, instruction.phone)
	return found
}

func preferredInstructionChannel(preferred string) string {
	if channel := strings.ToLower(strings.TrimSpace(preferred)); channel != "" {
		return channel
	}
	return instructionChannelWhatsApp
}

func (u *ConsumeDriverJobInstructionUseCase) sendOn(ctx context.Context, channel string, instruction driverInstruction, contact DriverContact) (instructionResult, error) {
	switch channel {
	case instructionChannelWhatsApp:
		instruction.phone = firstNonEmpty(contact.WhatsAppNumber, contact.Phone)
		result, err := u.deliverWhatsApp(ctx, instruction)
		result.channel = channel
		return result, err
	case instructionChannelSMS:
		return u.deliverPlain(ctx, instruction, channel, firstNonEmpty(contact.SMSNumber, contact.Phone), instruction.message), nil
	case instructionChannelEmail:
		subject := "New job " + firstNonEmpty(instruction.reference, instruction.jobID)
		return u.deliverPlain(ctx, instruction, channel, contact.Email, subject+"\n\n"+instruction.message), nil
	default:
		return instructionResult{channel, InstructionOutcomeNotSent, channel + " cannot carry a job instruction"}, nil
	}
}

// deliverPlain sends the instruction as an SMS or an email. Each channel has
// its own message id, so its charge reference stays stable.
func (u *ConsumeDriverJobInstructionUseCase) deliverPlain(ctx context.Context, instruction driverInstruction, channel, recipient, content string) instructionResult {
	if recipient == "" {
		return instructionResult{channel, InstructionOutcomeNotSent, "the driver has no " + channelLabel(channel) + " on file"}
	}
	if instruction.message == "" {
		return instructionResult{channel, InstructionOutcomeFailed, "the instruction has no message"}
	}
	_, err := u.text.Execute(ctx, SendMessageCommand{
		TenantID:         instruction.tenantID,
		Channel:          channel,
		Recipient:        recipient,
		Content:          content,
		NotificationType: domain.NotificationTypeJobAssignment,
		MessageID:        stableMessageID(instruction.eventID) + "-" + channel,
	})
	if err != nil {
		return instructionResult{channel, InstructionOutcomeFailed, failureReason(err, channel)}
	}
	return instructionResult{channel, InstructionOutcomeSent, ""}
}

func (u *ConsumeDriverJobInstructionUseCase) deliverWhatsApp(ctx context.Context, instruction driverInstruction) (instructionResult, error) {
	if instruction.phone == "" {
		return instructionResult{outcome: InstructionOutcomeNotSent, reason: "the driver has no phone number on this job"}, nil
	}
	// A tenant without its own WhatsApp number sends from the platform's.
	open, err := u.windowIsOpen(ctx, instruction)
	if err != nil {
		return instructionResult{}, err
	}
	if open {
		return u.deliverText(ctx, instruction)
	}
	sendErr := u.sendTemplate(ctx, instruction)
	var unrecorded *ConversationRecordError
	if errors.As(sendErr, &unrecorded) {
		return instructionResult{}, sendErr
	}
	if sendErr != nil {
		return instructionResult{outcome: InstructionOutcomeFailed, reason: failureReason(sendErr, instructionChannelWhatsApp)}, nil
	}
	return instructionResult{outcome: InstructionOutcomeSent}, nil
}

// deliverText keeps a failed recording an infrastructure error: the redelivery
// skips the send, which the outbox already holds, and records it again.
func (u *ConsumeDriverJobInstructionUseCase) deliverText(ctx context.Context, instruction driverInstruction) (instructionResult, error) {
	message, sendErr := u.sendText(ctx, instruction)
	if sendErr != nil {
		return instructionResult{outcome: InstructionOutcomeFailed, reason: failureReason(sendErr, instructionChannelWhatsApp)}, nil
	}
	if err := u.recordText(ctx, instruction, message); err != nil {
		return instructionResult{}, err
	}
	return instructionResult{outcome: InstructionOutcomeSent}, nil
}

func (u *ConsumeDriverJobInstructionUseCase) logMiss(instruction driverInstruction, result instructionResult) {
	u.log.Warn("driver_instruction_channel_failed",
		"tenant", instruction.tenantID, "job", instruction.jobID, "driver", instruction.driverID,
		"channel", result.channel, "outcome", result.outcome, "reason", result.reason)
}

// windowIsOpen is whether the driver wrote to the tenant's number in the last
// 24 hours. Inside it a plain message is allowed; outside, only a template.
func (u *ConsumeDriverJobInstructionUseCase) windowIsOpen(ctx context.Context, instruction driverInstruction) (bool, error) {
	conversation, found, err := u.conversations.FindConversationByTenantAndDriverPhone(ctx, instruction.tenantID, normalizeConversationPhone(instruction.phone))
	if err != nil {
		return false, fmt.Errorf("read conversation for driver %s: %w", instruction.driverID, err)
	}
	return found && !conversation.IsLocked(u.clock.Now()), nil
}

func (u *ConsumeDriverJobInstructionUseCase) sendText(ctx context.Context, instruction driverInstruction) (domain.OutboxMessage, error) {
	if instruction.message == "" {
		return domain.OutboxMessage{}, errors.New("the instruction has no message")
	}
	if sent, ok := u.alreadySent(instruction); ok {
		return sent, nil
	}
	return u.text.Execute(ctx, SendMessageCommand{
		TenantID:         instruction.tenantID,
		Channel:          "whatsapp",
		Recipient:        instruction.phone,
		Content:          instruction.message,
		NotificationType: domain.NotificationTypeJobAssignment,
		MessageID:        stableMessageID(instruction.eventID),
	})
}

// alreadySent finds the message this event already put on the wire, so a
// redelivery after a crash does not message the driver twice.
func (u *ConsumeDriverJobInstructionUseCase) alreadySent(instruction driverInstruction) (domain.OutboxMessage, bool) {
	if u.outbox == nil {
		return domain.OutboxMessage{}, false
	}
	message, found := u.outbox.FindByTenantAndID(instruction.tenantID, stableMessageID(instruction.eventID))
	return message, found && message.ProviderMessageID != ""
}

// recordText keeps the instruction in the conversation as a job_instruction so
// a reply or a failed receipt resolves to this job. The record id comes from
// the event, so recording again overwrites instead of duplicating.
func (u *ConsumeDriverJobInstructionUseCase) recordText(ctx context.Context, instruction driverInstruction, message domain.OutboxMessage) error {
	err := u.recorder.RecordJobInstructionText(ctx, JobInstructionTextRecord{
		TenantID:          instruction.tenantID,
		JobID:             instruction.jobID,
		DriverID:          instruction.driverID,
		DriverName:        u.driverName(ctx, instruction),
		Recipient:         instruction.phone,
		Text:              instruction.message,
		ProviderMessageID: message.ProviderMessageID,
		Status:            message.Status,
		JobReference:      instruction.reference,
		PickupLocation:    instruction.pickup,
		DeliveryLocation:  instruction.delivery,
		CargoDescription:  instruction.cargo,
		Priority:          instruction.priority,
		MessageID:         stableConversationMessageID(instruction.eventID),
	})
	if err != nil {
		u.log.Error("driver_instruction_record_failed", "tenant", instruction.tenantID, "job", instruction.jobID, "error", err)
		return fmt.Errorf("record driver instruction for job %s: %w", instruction.jobID, err)
	}
	return nil
}

func (u *ConsumeDriverJobInstructionUseCase) sendTemplate(ctx context.Context, instruction driverInstruction) error {
	if u.templateName == "" {
		return errors.New("no job instruction template is configured")
	}
	_, err := u.template.Execute(ctx, SendJobInstructionCommand{
		TenantID:              instruction.tenantID,
		JobID:                 instruction.jobID,
		DriverID:              instruction.driverID,
		Recipient:             instruction.phone,
		MessageID:             stableMessageID(instruction.eventID),
		ConversationMessageID: stableConversationMessageID(instruction.eventID),
		TemplateName:          u.templateName,
		Language:              u.language,
		DriverName:            u.driverName(ctx, instruction),
		JobReference:          instruction.reference,
		PickupLocation:        instruction.pickup,
		DeliveryLocation:      instruction.delivery,
		CargoDescription:      instruction.cargo,
		Priority:              instruction.priority,
		BeforeSend:            func(ctx context.Context) error { return u.chargeTemplate(ctx, instruction) },
	})
	return err
}

// chargeTemplate debits the wallet before the template goes out, the same rule
// every other tenant send follows. The text path is charged by SendMessage.
func (u *ConsumeDriverJobInstructionUseCase) chargeTemplate(ctx context.Context, instruction driverInstruction) error {
	if u.charger == nil || instruction.tenantID == identity.SystemTenantID {
		return nil
	}
	return u.charger.Charge(ctx, UsageCharge{
		TenantID:  instruction.tenantID,
		Channel:   "whatsapp",
		Quantity:  1,
		Reason:    "whatsapp job instruction to " + instruction.phone,
		Reference: stableMessageID(instruction.eventID),
	})
}

func (u *ConsumeDriverJobInstructionUseCase) driverName(ctx context.Context, instruction driverInstruction) string {
	if u.drivers == nil {
		return defaultInstructionDriverName
	}
	linked, err := u.drivers.DriversByPhone(ctx, instruction.phone)
	if err != nil {
		return defaultInstructionDriverName
	}
	for _, driver := range linked {
		if driver.DriverID == instruction.driverID && driver.TenantID == instruction.tenantID && strings.TrimSpace(driver.Name) != "" {
			return strings.TrimSpace(driver.Name)
		}
	}
	return defaultInstructionDriverName
}

// report sends one attempt to dispatch. A fallback attempt gets its own event
// id, since outcomes are stored once per event.
func (u *ConsumeDriverJobInstructionUseCase) report(ctx context.Context, instruction driverInstruction, result instructionResult, fallback bool) {
	eventID := instruction.eventID
	if fallback {
		eventID += "-" + result.channel
	}
	err := u.reporter.ReportDriverInstruction(ctx, DriverInstructionReport{
		TenantID: instruction.tenantID,
		JobID:    instruction.jobID,
		EventID:  eventID,
		DriverID: instruction.driverID,
		Outcome:  result.outcome,
		Channel:  result.channel,
		Reason:   result.reason,
	})
	if err != nil {
		u.log.Error("driver_instruction_report_failed", "tenant", instruction.tenantID, "job", instruction.jobID, "channel", result.channel, "outcome", result.outcome, "error", err)
	}
}

func failureReason(err error, channel string) string {
	switch {
	case errors.Is(err, ErrInsufficientFunds):
		return "wallet balance is too low"
	case errors.Is(err, ErrChannelDisabled):
		return channelLabel(channel) + " messaging is switched off"
	default:
		return err.Error()
	}
}

func channelLabel(channel string) string {
	switch channel {
	case instructionChannelWhatsApp:
		return "WhatsApp"
	case instructionChannelSMS:
		return "SMS number"
	default:
		return channel
	}
}
