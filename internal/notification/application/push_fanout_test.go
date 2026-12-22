package application

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/truckmoov/services-go/internal/notification/domain"
	"github.com/truckmoov/services-go/pkg/eventbus"
	"github.com/truckmoov/services-go/pkg/identity"
)

type sentPush struct {
	tenantID, userID string
	message          domain.PushMessage
}

type recordingPushProvider struct {
	sent []sentPush
	sms  []string
	err  error
}

func (p *recordingPushProvider) Send(_ context.Context, tenantID, channel, recipient, content string) (string, error) {
	if channel == "sms" {
		p.sms = append(p.sms, recipient)
		return domain.StatusSent, nil
	}
	if channel != domain.ChannelPush {
		return domain.StatusFailed, errors.New("wrong channel " + channel)
	}
	if p.err != nil {
		return domain.StatusFailed, p.err
	}
	var message domain.PushMessage
	_ = json.Unmarshal([]byte(content), &message)
	p.sent = append(p.sent, sentPush{tenantID: tenantID, userID: recipient, message: message})
	return domain.StatusSent, nil
}

type stubRecipients struct{ users []PushRecipient }

func (s stubRecipients) Recipients(context.Context, string) ([]PushRecipient, error) {
	return s.users, nil
}

type stubScope struct {
	vehicles    []string
	wholeTenant bool
	err         error
}

func (s stubScope) VehicleScope(context.Context, string, string) ([]string, bool, error) {
	return s.vehicles, s.wholeTenant, s.err
}

type stubDevices struct{ users map[string]bool }

func (stubDevices) SaveDevice(context.Context, domain.PushDevice) error            { return nil }
func (stubDevices) DeleteUserDevice(context.Context, string, string, string) error { return nil }
func (stubDevices) DeleteToken(context.Context, string) error                      { return nil }
func (stubDevices) TokensFor(context.Context, string, string) ([]string, error)    { return nil, nil }
func (s stubDevices) UsersWithDevices(context.Context, string) (map[string]bool, error) {
	return s.users, nil
}

type fakePushCounter struct{ counts map[string]int64 }

func (c *fakePushCounter) Increment(_ context.Context, key string, _ time.Duration) (int64, error) {
	c.counts[key]++
	return c.counts[key], nil
}

func (c *fakePushCounter) Decrement(_ context.Context, key string) error {
	c.counts[key]--
	return nil
}

type pushHarness struct {
	fanout   *PushFanout
	provider *recordingPushProvider
}

func newPushHarness(users []PushRecipient, scope stubScope) pushHarness {
	provider := &recordingPushProvider{}
	send := NewSendMessageUseCase(newFakeOutboxRepository(), provider, &fakeDeliveryPublisher{}, nil, &recordingCharger{},
		fixedNotificationClock{now: time.Date(2026, 11, 18, 9, 0, 0, 0, time.UTC)}, fixedNotificationIDGenerator{id: "1"}, "default")
	withDevices := map[string]bool{}
	for i, user := range users {
		withDevices[user.ID] = true
		if user.Permissions == nil {
			users[i].Permissions = identity.RolePermissions(user.Role, "tenant-a")
		}
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	fanout := NewPushFanout(send, stubRecipients{users: users}, scope, stubDevices{users: withDevices}, newFakeEventClaims(),
		&fakePushCounter{counts: map[string]int64{}},
		PushLimits{CoalesceWindow: 10 * time.Minute, UserCap: 8, UserCapWindow: 10 * time.Minute}, logger)
	return pushHarness{fanout: fanout, provider: provider}
}

func dispatcher(id string) PushRecipient { return PushRecipient{ID: id, Role: "DISPATCHER"} }

func envelope(id, eventType string, data map[string]any) eventbus.EventEnvelope {
	return eventbus.EventEnvelope{ID: id, Type: eventType, TenantID: "tenant-a", Data: data}
}

func alertEnvelope(id, alertType, severity, vehicleID string) eventbus.EventEnvelope {
	return envelope(id, "alert.triggered", map[string]any{
		"alert_id": "alert-" + id, "alert_type": alertType, "severity": severity, "vehicle_id": vehicleID,
	})
}

func TestPushMapsEachEventToItsKindAndID(t *testing.T) {
	cases := []struct {
		name     string
		handle   func(*PushFanout) func(context.Context, eventbus.EventEnvelope) error
		event    eventbus.EventEnvelope
		kind, id string
	}{
		{"alert", func(f *PushFanout) func(context.Context, eventbus.EventEnvelope) error { return f.HandleAlert },
			alertEnvelope("e1", "road_speeding", "high", "veh-1"), domain.PushKindAlert, "e1"},
		{"alert without alert_id still opens the stored alert", func(f *PushFanout) func(context.Context, eventbus.EventEnvelope) error { return f.HandleAlert },
			envelope("e2", "alert.triggered", map[string]any{"alert_type": "eta_breach", "severity": "medium", "vehicle_id": "veh-2"}), domain.PushKindAlert, "e2"},
		{"job assigned", func(f *PushFanout) func(context.Context, eventbus.EventEnvelope) error { return f.HandleJobStatus },
			envelope("e3", "job.status.changed", map[string]any{"job_id": "job-1", "new_status": "assigned"}), domain.PushKindJob, "job-1"},
		{"job delivered", func(f *PushFanout) func(context.Context, eventbus.EventEnvelope) error { return f.HandleJobStatus },
			envelope("e4", "job.status.changed", map[string]any{"job_id": "job-2", "new_status": "delivered"}), domain.PushKindJob, "job-2"},
		{"job cancelled", func(f *PushFanout) func(context.Context, eventbus.EventEnvelope) error { return f.HandleJobStatus },
			envelope("e5", "job.status.changed", map[string]any{"job_id": "job-3", "new_status": "cancelled"}), domain.PushKindJob, "job-3"},
		{"offer created", func(f *PushFanout) func(context.Context, eventbus.EventEnvelope) error { return f.HandleJobOffer },
			envelope("e6", "job.offer.created", map[string]any{"job_id": "job-4", "offer_id": "off-1", "status": "pending"}), domain.PushKindJobOffer, "job-4"},
		{"offer responded", func(f *PushFanout) func(context.Context, eventbus.EventEnvelope) error { return f.HandleJobOffer },
			envelope("e7", "job.offer.responded", map[string]any{"job_id": "job-5", "offer_id": "off-2", "status": "accepted"}), domain.PushKindJobOffer, "job-5"},
		{"whatsapp message", func(f *PushFanout) func(context.Context, eventbus.EventEnvelope) error { return f.HandleActivity },
			envelope("e8", "activity.logged", map[string]any{"action": "whatsapp.message.received", "metadata": map[string]any{"conversation_id": "conv-1", "preview": "On my way"}}), domain.PushKindConversation, "conv-1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newPushHarness([]PushRecipient{dispatcher("u1")}, stubScope{})
			if err := tc.handle(h.fanout)(context.Background(), tc.event); err != nil {
				t.Fatal(err)
			}
			if len(h.provider.sent) != 1 {
				t.Fatalf("want one push, got %d", len(h.provider.sent))
			}
			got := h.provider.sent[0].message
			if got.Kind != tc.kind || got.ID != tc.id || got.Title == "" || got.Body == "" || got.CollapseKey == "" {
				t.Fatalf("unexpected push %+v", got)
			}
		})
	}
}

func TestPushIgnoresEventsNotWorthAPush(t *testing.T) {
	h := newPushHarness([]PushRecipient{dispatcher("u1")}, stubScope{})
	ctx := context.Background()
	_ = h.fanout.HandleJobStatus(ctx, envelope("e1", "job.status.changed", map[string]any{"job_id": "j", "new_status": "en-route"}))
	_ = h.fanout.HandleActivity(ctx, envelope("e2", "activity.logged", map[string]any{"action": "job.created"}))
	_ = h.fanout.HandleAlert(ctx, alertEnvelope("e3", "geofence_entry", "low", "veh-1"))
	_ = h.fanout.HandleAlert(ctx, alertEnvelope("e4", "geofence_entry", "", "veh-1"))
	if len(h.provider.sent) != 0 {
		t.Fatalf("want no pushes, got %+v", h.provider.sent)
	}
}

func TestPushHonoursEachPreference(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		preference string
		send       func(*PushFanout) error
	}{
		{"pushAlerts", func(f *PushFanout) error {
			return f.HandleAlert(ctx, alertEnvelope("e1", "road_speeding", "high", "v"))
		}},
		{"geofenceAlerts", func(f *PushFanout) error {
			return f.HandleAlert(ctx, alertEnvelope("e1", "geofence_exit", "high", "v"))
		}},
		{"incidentAlerts", func(f *PushFanout) error {
			return f.HandleAlert(ctx, alertEnvelope("e1", "route_deviation", "high", "v"))
		}},
		{"deviceOffline", func(f *PushFanout) error {
			return f.HandleAlert(ctx, alertEnvelope("e1", "tracker_offline", "medium", "v"))
		}},
		{"jobAssignment", func(f *PushFanout) error {
			return f.HandleJobStatus(ctx, envelope("e1", "job.status.changed", map[string]any{"job_id": "j", "new_status": "assigned"}))
		}},
		{"jobAssignment", func(f *PushFanout) error {
			return f.HandleJobOffer(ctx, envelope("e1", "job.offer.created", map[string]any{"job_id": "j"}))
		}},
		{"jobCompletion", func(f *PushFanout) error {
			return f.HandleJobStatus(ctx, envelope("e1", "job.status.changed", map[string]any{"job_id": "j", "new_status": "delivered"}))
		}},
		{"jobCompletion", func(f *PushFanout) error {
			return f.HandleJobStatus(ctx, envelope("e1", "job.status.changed", map[string]any{"job_id": "j", "new_status": "cancelled"}))
		}},
	}
	for _, tc := range cases {
		off := PushRecipient{ID: "off", Role: "DISPATCHER", Preferences: map[string]bool{tc.preference: false}}
		on := PushRecipient{ID: "on", Role: "DISPATCHER", Preferences: map[string]bool{tc.preference: true}}
		h := newPushHarness([]PushRecipient{off, on}, stubScope{})
		if err := tc.send(h.fanout); err != nil {
			t.Fatal(err)
		}
		if len(h.provider.sent) != 1 || h.provider.sent[0].userID != "on" {
			t.Fatalf("%s off must stop the push: %+v", tc.preference, h.provider.sent)
		}
	}
	h := newPushHarness([]PushRecipient{{ID: "u", Role: "DISPATCHER", Preferences: map[string]bool{"geofenceAlerts": false}}}, stubScope{})
	_ = h.fanout.HandleAlert(ctx, alertEnvelope("e9", "road_speeding", "high", "v"))
	if len(h.provider.sent) != 1 {
		t.Fatal("geofenceAlerts must not silence incident alerts")
	}
}

func TestOwnerOperatorOnlyHearsAboutVehiclesInScope(t *testing.T) {
	ctx := context.Background()
	operator := PushRecipient{ID: "oo", Role: "OWNER_OPERATOR", OrganizationType: "owner_operator"}
	cases := []struct {
		name  string
		scope stubScope
		want  int
	}{
		{"in scope", stubScope{vehicles: []string{"veh-1"}}, 1},
		{"out of scope", stubScope{vehicles: []string{"veh-9"}}, 0},
		{"whole tenant", stubScope{wholeTenant: true}, 1},
		{"unresolved scope fails closed", stubScope{err: errors.New("fleet down")}, 0},
	}
	for _, tc := range cases {
		h := newPushHarness([]PushRecipient{operator}, tc.scope)
		_ = h.fanout.HandleAlert(ctx, alertEnvelope("e1", "road_speeding", "high", "veh-1"))
		if len(h.provider.sent) != tc.want {
			t.Fatalf("%s: want %d pushes, got %d", tc.name, tc.want, len(h.provider.sent))
		}
	}

	h := newPushHarness([]PushRecipient{operator}, stubScope{wholeTenant: true})
	_ = h.fanout.HandleJobStatus(ctx, envelope("e2", "job.status.changed", map[string]any{"job_id": "j", "new_status": "assigned"}))
	_ = h.fanout.HandleJobOffer(ctx, envelope("e3", "job.offer.created", map[string]any{"job_id": "j"}))
	if len(h.provider.sent) != 0 {
		t.Fatalf("an event with no vehicle is tenant-wide and only for ops roles: %+v", h.provider.sent)
	}
}

func TestNoPushReachesAnyoneWithNoTenantAccess(t *testing.T) {
	h := newPushHarness([]PushRecipient{
		{ID: "untyped", Role: "OWNER_OPERATOR"},
		{ID: "guest", Role: "OWNER_OPERATOR", OrganizationType: "enterprise"},
		{ID: "fp", Role: "ENTERPRISE_ADMIN", OrganizationType: "fleet_provider"},
	}, stubScope{wholeTenant: true})
	_ = h.fanout.HandleAlert(context.Background(), alertEnvelope("e1", "road_speeding", "high", "veh-1"))
	if len(h.provider.sent) != 0 {
		t.Fatalf("want no pushes, got %+v", h.provider.sent)
	}
}

func TestConversationPushGoesToMessagingRoles(t *testing.T) {
	h := newPushHarness([]PushRecipient{
		{ID: "fin", Role: "FINANCE_VIEWER"},
		{ID: "oo", Role: "OWNER_OPERATOR", OrganizationType: "owner_operator"},
		{ID: "guest", Role: "OWNER_OPERATOR", OrganizationType: "enterprise"},
		dispatcher("d"),
	}, stubScope{})
	_ = h.fanout.HandleActivity(context.Background(), envelope("e1", "activity.logged", map[string]any{
		"action": "whatsapp.message.received", "metadata": map[string]any{"conversation_id": "c1"},
	}))
	got := map[string]bool{}
	for _, push := range h.provider.sent {
		got[push.userID] = true
	}
	if len(got) != 2 || !got["oo"] || !got["d"] {
		t.Fatalf("want the organisation's owner operator and dispatcher only, got %v", got)
	}
}

func TestPushFollowsResolvedPermissionsNotRole(t *testing.T) {
	trimmed := PushRecipient{ID: "trimmed", Role: "DISPATCHER", PhoneNumber: "+2348000000009",
		Preferences: map[string]bool{"smsAlerts": true}, Permissions: []string{"tenant.dispatch.read"}}
	h := newPushHarness([]PushRecipient{trimmed}, stubScope{})
	ctx := context.Background()
	_ = h.fanout.HandleAlert(ctx, alertEnvelope("e1", "road_speeding", "critical", "veh-1"))
	_ = h.fanout.HandleActivity(ctx, envelope("e2", "activity.logged", map[string]any{
		"action": "whatsapp.message.received", "metadata": map[string]any{"conversation_id": "c1", "preview": "secret"},
	}))
	if len(h.provider.sent) != 0 || len(h.provider.sms) != 0 {
		t.Fatalf("alerts and messaging were taken away, want nothing, got %+v %v", h.provider.sent, h.provider.sms)
	}
	_ = h.fanout.HandleJobStatus(ctx, envelope("e3", "job.status.changed", map[string]any{"job_id": "j1", "new_status": "assigned"}))
	if len(h.provider.sent) != 1 {
		t.Fatalf("dispatch is still held, want the job push, got %+v", h.provider.sent)
	}
}

func TestPushIsSentOncePerEventAndUser(t *testing.T) {
	h := newPushHarness([]PushRecipient{dispatcher("u1")}, stubScope{})
	event := alertEnvelope("e1", "road_speeding", "high", "veh-1")
	_ = h.fanout.HandleAlert(context.Background(), event)
	_ = h.fanout.HandleAlert(context.Background(), event)
	if len(h.provider.sent) != 1 {
		t.Fatalf("redelivery must not push twice, got %d", len(h.provider.sent))
	}
}

func TestPushSkipsTheActor(t *testing.T) {
	h := newPushHarness([]PushRecipient{dispatcher("actor"), dispatcher("other")}, stubScope{})
	event := envelope("e1", "job.status.changed", map[string]any{"job_id": "j", "new_status": "assigned"})
	event.Actor = map[string]any{"id": "actor"}
	_ = h.fanout.HandleJobStatus(context.Background(), event)
	if len(h.provider.sent) != 1 || h.provider.sent[0].userID != "other" {
		t.Fatalf("the actor must not be told about their own action: %+v", h.provider.sent)
	}
}

func TestPushSkipsUsersWithoutADevice(t *testing.T) {
	h := newPushHarness([]PushRecipient{dispatcher("u1")}, stubScope{})
	h.fanout.devices = stubDevices{users: map[string]bool{}}
	_ = h.fanout.HandleAlert(context.Background(), alertEnvelope("e1", "road_speeding", "high", "veh-1"))
	if len(h.provider.sent) != 0 {
		t.Fatal("a user with no app install has nothing to push to")
	}
}

func TestPushCoalescesRepeatsOfTheSameKey(t *testing.T) {
	h := newPushHarness([]PushRecipient{dispatcher("u1")}, stubScope{})
	ctx := context.Background()
	for _, id := range []string{"e1", "e2", "e3", "e4", "e5"} {
		_ = h.fanout.HandleAlert(ctx, alertEnvelope(id, "road_speeding", "high", "veh-1"))
	}
	_ = h.fanout.HandleAlert(ctx, alertEnvelope("e6", "geofence_exit", "high", "veh-1"))
	_ = h.fanout.HandleAlert(ctx, alertEnvelope("e7", "road_speeding", "high", "veh-2"))
	if len(h.provider.sent) != 3 {
		t.Fatalf("want one push per vehicle and alert type, got %d", len(h.provider.sent))
	}
}

func TestPushCapSendsOneDigestThenStaysSilent(t *testing.T) {
	h := newPushHarness([]PushRecipient{dispatcher("u1")}, stubScope{})
	ctx := context.Background()
	for i := 0; i < 20; i++ {
		_ = h.fanout.HandleJobStatus(ctx, envelope("e"+string(rune('a'+i)), "job.status.changed", map[string]any{
			"job_id": "job-" + string(rune('a'+i)), "new_status": "assigned",
		}))
	}
	if len(h.provider.sent) != 11 {
		t.Fatalf("want 8 pushes and 3 digest refreshes, got %d", len(h.provider.sent))
	}
	for i, want := range map[int]string{8: "1 more update — open Fleet Pro", 9: "5 more updates — open Fleet Pro", 10: "10 more updates — open Fleet Pro"} {
		digest := h.provider.sent[i].message
		if digest.Kind != domain.PushKindAlert || digest.ID != "" || digest.Body != want || digest.CollapseKey != "digest:u1" {
			t.Fatalf("unexpected digest %d: %+v", i, digest)
		}
	}
}

func TestFailedPushIsRetriedOnRedelivery(t *testing.T) {
	h := newPushHarness([]PushRecipient{dispatcher("u1")}, stubScope{})
	event := alertEnvelope("e1", "road_speeding", "high", "veh-1")
	h.provider.err = errors.New("fcm 503")
	if err := h.fanout.HandleAlert(context.Background(), event); err == nil {
		t.Fatal("a failed push must be returned so JetStream redelivers")
	}
	h.provider.err = nil
	if err := h.fanout.HandleAlert(context.Background(), event); err != nil {
		t.Fatal(err)
	}
	if len(h.provider.sent) != 1 {
		t.Fatalf("the redelivery must not be coalesced away, got %d", len(h.provider.sent))
	}
}

func TestFailedAttemptsDoNotUseUpTheCap(t *testing.T) {
	h := newPushHarness([]PushRecipient{dispatcher("u1")}, stubScope{})
	ctx := context.Background()
	failing := alertEnvelope("route", "route_deviation", "high", "veh-1")
	h.provider.err = errors.New("fcm 503")
	for i := 0; i < 12; i++ {
		_ = h.fanout.HandleAlert(ctx, failing)
	}
	h.provider.err = nil
	if err := h.fanout.HandleAlert(ctx, envelope("eta", "alert.triggered", map[string]any{
		"alert_id": "alt-eta", "alert_type": "eta_breach", "severity": "high",
	})); err != nil {
		t.Fatal(err)
	}
	if len(h.provider.sent) != 1 || h.provider.sent[0].message.ID != "eta" || h.provider.sent[0].message.Body == "" {
		t.Fatalf("eta_breach must be pushed, got %+v", h.provider.sent)
	}
}

func TestPushCarriesAStableDeliveryID(t *testing.T) {
	h := newPushHarness([]PushRecipient{dispatcher("u1")}, stubScope{})
	_ = h.fanout.HandleAlert(context.Background(), alertEnvelope("e1", "road_speeding", "high", "veh-1"))
	if len(h.provider.sent) != 1 || h.provider.sent[0].message.DeliveryID != "push_e1_u1" {
		t.Fatalf("want a delivery id tied to the event and user, got %+v", h.provider.sent)
	}
}

func TestHighAlertsAreTextedToOptedInUsersWithANumber(t *testing.T) {
	optedIn := PushRecipient{ID: "u1", Role: "DISPATCHER", PhoneNumber: "+2348000000001", Preferences: map[string]bool{"smsAlerts": true}}
	noNumber := PushRecipient{ID: "u2", Role: "DISPATCHER", Preferences: map[string]bool{"smsAlerts": true}}
	optedOut := PushRecipient{ID: "u3", Role: "DISPATCHER", PhoneNumber: "+2348000000003"}
	fuelOff := PushRecipient{ID: "u4", Role: "DISPATCHER", PhoneNumber: "+2348000000004", Preferences: map[string]bool{"smsAlerts": true, "fuelAlerts": false}}
	h := newPushHarness([]PushRecipient{optedIn, noNumber, optedOut, fuelOff}, stubScope{})

	if err := h.fanout.HandleAlert(context.Background(), alertEnvelope("e1", "fuel_drop", "high", "veh-1")); err != nil {
		t.Fatal(err)
	}
	if err := h.fanout.HandleAlert(context.Background(), alertEnvelope("e1", "fuel_drop", "high", "veh-1")); err != nil {
		t.Fatal(err)
	}
	if err := h.fanout.HandleAlert(context.Background(), alertEnvelope("e2", "road_speeding", "medium", "veh-1")); err != nil {
		t.Fatal(err)
	}
	if len(h.provider.sms) != 1 || h.provider.sms[0] != "+2348000000001" {
		t.Fatalf("want one text to u1, got %v", h.provider.sms)
	}
}

func TestLowViolationAlertIsTextedAndNamedByItsRule(t *testing.T) {
	optedIn := PushRecipient{ID: "u1", Role: "OWNER_OPERATOR", OrganizationType: "owner_operator", PhoneNumber: "+2348000000001", Preferences: map[string]bool{"smsAlerts": true}}
	h := newPushHarness([]PushRecipient{optedIn}, stubScope{wholeTenant: true})
	event := envelope("e1", "alert.triggered", map[string]any{
		"alert_type": "violation", "severity": "low", "vehicle_id": "veh-1", "violation_type": "harsh_braking",
		"rule_name": "Brake", "recorded_value": "0.57 g", "threshold": "0.4 g",
	})
	if err := h.fanout.HandleAlert(context.Background(), event); err != nil {
		t.Fatal(err)
	}
	if len(h.provider.sms) != 1 {
		t.Fatalf("a low violation still texts the opted-in owner, got %v", h.provider.sms)
	}
}

func ticketEnvelope(id, eventType string, data map[string]any) eventbus.EventEnvelope {
	event := envelope(id, eventType, data)
	event.Subject = "tm.tenant-a." + eventType
	return event
}

func TestSupportTicketPushGoesToTheReporterOnly(t *testing.T) {
	reporter := PushRecipient{ID: "u-reporter", Role: "FLEET_MANAGER"}
	h := newPushHarness([]PushRecipient{dispatcher("u1"), reporter}, stubScope{})
	ctx := context.Background()

	if err := h.fanout.HandleSupportTicket(ctx, ticketEnvelope("e1", "support_ticket.replied", map[string]any{
		"ticket_id": "t-1", "reporter_user_id": "u-reporter", "ticket_ref": "TCK-0042",
	})); err != nil {
		t.Fatal(err)
	}
	if err := h.fanout.HandleSupportTicket(ctx, ticketEnvelope("e2", "support_ticket.status_changed", map[string]any{
		"ticket_id": "t-2", "reporter_user_id": "u-reporter", "status": "waiting_on_tenant",
	})); err != nil {
		t.Fatal(err)
	}
	if len(h.provider.sent) != 2 {
		t.Fatalf("want two pushes to the reporter, got %+v", h.provider.sent)
	}
	replied, moved := h.provider.sent[0], h.provider.sent[1]
	if replied.userID != "u-reporter" || replied.message.Kind != domain.PushKindTicket || replied.message.ID != "t-1" || replied.message.Body != "Support replied to TCK-0042." {
		t.Fatalf("unexpected reply push %+v", replied)
	}
	if moved.userID != "u-reporter" || moved.message.Body != "Your ticket is now Waiting on you." {
		t.Fatalf("unexpected status push %+v", moved)
	}
}

func TestSupportTicketPushNeedsTheReporterAndSkipsTheirOwnChange(t *testing.T) {
	h := newPushHarness([]PushRecipient{{ID: "u-reporter", Role: "FLEET_MANAGER"}}, stubScope{})
	ctx := context.Background()

	_ = h.fanout.HandleSupportTicket(ctx, ticketEnvelope("e1", "support_ticket.replied", map[string]any{"ticket_id": "t-1"}))
	own := ticketEnvelope("e2", "support_ticket.status_changed", map[string]any{
		"ticket_id": "t-1", "reporter_user_id": "u-reporter", "status": "closed",
	})
	own.Actor = map[string]any{"id": "u-reporter"}
	_ = h.fanout.HandleSupportTicket(ctx, own)
	_ = h.fanout.HandleSupportTicket(ctx, ticketEnvelope("e3", "support_ticket.customer_replied", map[string]any{
		"ticket_id": "t-1", "reporter_user_id": "u-reporter",
	}))
	if len(h.provider.sent) != 0 {
		t.Fatalf("expected no pushes, got %+v", h.provider.sent)
	}
}

func TestDeviceInsightsPushOpensThatDaysSummary(t *testing.T) {
	h := newPushHarness([]PushRecipient{{ID: "u1", Role: "ENTERPRISE_ADMIN"}}, stubScope{wholeTenant: true})
	event := envelope("e1", "device.insights.ready", map[string]any{"digest_id": "dig-1", "day": "2026-12-16", "body": "1 of 1 trackers online"})
	if err := h.fanout.HandleDeviceInsights(context.Background(), event); err != nil {
		t.Fatal(err)
	}
	if len(h.provider.sent) != 1 {
		t.Fatalf("want one push, got %d", len(h.provider.sent))
	}
	got := h.provider.sent[0].message
	if got.Kind != domain.PushKindDeviceDigest || got.ID != "dig-1" || got.Link != "/device-insights?day=2026-12-16" {
		t.Fatalf("unexpected push %+v", got)
	}
}

func TestDeviceNoticesOpenTheVehicleWhenLiveAndTheDeviceBefore(t *testing.T) {
	h := newPushHarness([]PushRecipient{{ID: "u1", Role: "ENTERPRISE_ADMIN"}}, stubScope{wholeTenant: true})
	ctx := context.Background()
	_ = h.fanout.HandleDeviceNotice(ctx, envelope("e1", "device.communicating", map[string]any{"device_id": "dev-1", "plate": "LSD-123-AB"}))
	_ = h.fanout.HandleDeviceNotice(ctx, envelope("e2", "device.live", map[string]any{"vehicle_id": "veh-1", "plate": "LSD-123-AB"}))
	_ = h.fanout.HandleDeviceNotice(ctx, envelope("e3", "device.live", map[string]any{"plate": "LSD-123-AB"}))
	if len(h.provider.sent) != 2 {
		t.Fatalf("want two pushes, got %+v", h.provider.sent)
	}
	communicating, live := h.provider.sent[0].message, h.provider.sent[1].message
	if communicating.Kind != domain.PushKindDevice || communicating.ID != "dev-1" {
		t.Fatalf("unexpected communicating push %+v", communicating)
	}
	if live.Kind != domain.PushKindVehicle || live.ID != "veh-1" {
		t.Fatalf("unexpected live push %+v", live)
	}
}
