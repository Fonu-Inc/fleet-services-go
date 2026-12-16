package application

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/truckmoov/services-go/internal/notification/domain"
	"github.com/truckmoov/services-go/pkg/eventbus"
	"github.com/truckmoov/services-go/pkg/identity"
)

type PushRecipient struct {
	ID               string
	Role             string
	OrganizationType string
	Preferences      map[string]bool
	PhoneNumber      string
	Permissions      []string
}

type PushRecipientReader interface {
	Recipients(ctx context.Context, tenantID string) ([]PushRecipient, error)
}

type VehicleScopeReader interface {
	VehicleScope(ctx context.Context, tenantID, userID string) (vehicleIDs []string, wholeTenant bool, err error)
}

type PushCounter interface {
	Increment(ctx context.Context, key string, window time.Duration) (int64, error)
	Decrement(ctx context.Context, key string) error
}

type PushLimits struct {
	CoalesceWindow time.Duration
	UserCap        int
	UserCapWindow  time.Duration
}

var opsRoles = map[string]bool{
	"ENTERPRISE_ADMIN":   true,
	"AGGREGATOR_ADMIN":   true,
	"OPERATIONS_MANAGER": true,
	"DISPATCHER":         true,
}

const (
	ownerOperatorRole  = "OWNER_OPERATOR"
	pushDigestCategory = "digest"
)

type pushAudience int

const (
	audienceOps pushAudience = iota
	audienceMessaging
	audienceUser
	audienceAccount
)

type pushEvent struct {
	tenantID    string
	eventID     string
	actorID     string
	audience    pushAudience
	permission  string
	userID      string
	vehicleID   string
	preference  string
	coalesceKey string
	message     domain.PushMessage
}

type PushFanout struct {
	send       *SendMessageUseCase
	recipients PushRecipientReader
	scope      VehicleScopeReader
	devices    PushDeviceRepository
	claims     EventClaimStore
	counter    PushCounter
	limits     PushLimits
	log        *slog.Logger
}

func NewPushFanout(
	send *SendMessageUseCase,
	recipients PushRecipientReader,
	scope VehicleScopeReader,
	devices PushDeviceRepository,
	claims EventClaimStore,
	counter PushCounter,
	limits PushLimits,
	log *slog.Logger,
) *PushFanout {
	return &PushFanout{send: send, recipients: recipients, scope: scope, devices: devices, claims: claims, counter: counter, limits: limits, log: log}
}

func (f *PushFanout) deliver(ctx context.Context, event pushEvent) error {
	if event.eventID == "" || event.tenantID == "" {
		return nil
	}
	recipients, err := f.recipients.Recipients(ctx, event.tenantID)
	if err != nil {
		return fmt.Errorf("read push recipients: %w", err)
	}
	withDevices, err := f.devices.UsersWithDevices(ctx, event.tenantID)
	if err != nil {
		return fmt.Errorf("read push devices: %w", err)
	}
	var failures int
	for _, recipient := range recipients {
		if !withDevices[recipient.ID] || recipient.ID == event.actorID || !f.wants(ctx, event, recipient) {
			continue
		}
		key := strings.Join([]string{"push", event.eventID, recipient.ID, domain.ChannelPush}, "|")
		if _, sendErr := sendOnce(ctx, f.claims, key, func() error {
			return f.pushWithLimits(ctx, event, recipient.ID)
		}); sendErr != nil {
			failures++
			f.log.Warn("push_send_failed", "event_id", event.eventID, "kind", event.message.Kind, "error", sendErr)
		}
	}
	if failures > 0 {
		return fmt.Errorf("push %s: %d recipient(s) failed", event.eventID, failures)
	}
	return nil
}

func (f *PushFanout) wants(ctx context.Context, event pushEvent, recipient PushRecipient) bool {
	if !preferenceOn(recipient, "pushAlerts") || !preferenceOn(recipient, event.preference) {
		return false
	}
	return f.inAudience(ctx, event, recipient)
}

func (f *PushFanout) inAudience(ctx context.Context, event pushEvent, recipient PushRecipient) bool {
	if noTenantAccess(recipient) {
		return false
	}
	if event.audience == audienceUser {
		return recipient.ID == event.userID
	}
	if !slices.Contains(recipient.Permissions, event.permission) {
		return false
	}
	if event.audience == audienceMessaging || opsRoles[recipient.Role] {
		return true
	}
	if event.audience == audienceAccount {
		return recipient.Role == ownerOperatorRole
	}
	if recipient.Role != ownerOperatorRole || event.vehicleID == "" {
		return false
	}
	vehicleIDs, wholeTenant, err := f.scope.VehicleScope(ctx, event.tenantID, recipient.ID)
	if err != nil {
		// Fail closed: an unresolved scope must not leak another operator's vehicle.
		f.log.Warn("push_scope_unresolved", "user_id", recipient.ID, "error", err)
		return false
	}
	if wholeTenant {
		return true
	}
	for _, id := range vehicleIDs {
		if id == event.vehicleID {
			return true
		}
	}
	return false
}

func preferenceOn(recipient PushRecipient, key string) bool {
	on, set := recipient.Preferences[key]
	return !set || on
}

func noTenantAccess(recipient PushRecipient) bool {
	return identity.NoTenantAccess(recipient.Role, recipient.OrganizationType)
}

func dataString(envelope eventbus.EventEnvelope, key string) string {
	value, _ := envelope.Data[key].(string)
	return strings.TrimSpace(value)
}

func actorID(envelope eventbus.EventEnvelope) string {
	id, _ := envelope.Actor["id"].(string)
	return id
}

func humanize(value string) string {
	if value == "" {
		return "Vehicle alert"
	}
	words := strings.ReplaceAll(value, "_", " ")
	return strings.ToUpper(words[:1]) + words[1:]
}

func truncate(value string, max int) string {
	if utf8.RuneCountInString(value) <= max {
		return value
	}
	return string([]rune(value)[:max-1]) + "…"
}
