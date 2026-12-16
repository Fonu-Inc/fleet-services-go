package eventbus

import (
	"errors"
	"strings"
	"testing"

	"github.com/nats-io/nats.go"
)

func subjectsOverlap(a, b string) bool {
	at, bt := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(at) && i < len(bt); i++ {
		if at[i] == ">" || bt[i] == ">" {
			return true
		}
		if at[i] != "*" && bt[i] != "*" && at[i] != bt[i] {
			return false
		}
	}
	return len(at) == len(bt)
}

type fakeStreams struct {
	streams   map[string]*nats.StreamConfig
	failAdd   map[string]error
	failUpd   map[string]error
	updateLog []string
}

func newFakeStreams() *fakeStreams {
	return &fakeStreams{streams: map[string]*nats.StreamConfig{}, failAdd: map[string]error{}, failUpd: map[string]error{}}
}

func (f *fakeStreams) overlaps(cfg *nats.StreamConfig) bool {
	for name, other := range f.streams {
		if name == cfg.Name {
			continue
		}
		for _, a := range cfg.Subjects {
			for _, b := range other.Subjects {
				if subjectsOverlap(a, b) {
					return true
				}
			}
		}
	}
	return false
}

func (f *fakeStreams) StreamInfo(name string, _ ...nats.JSOpt) (*nats.StreamInfo, error) {
	cfg, ok := f.streams[name]
	if !ok {
		return nil, nats.ErrStreamNotFound
	}
	return &nats.StreamInfo{Config: *cfg}, nil
}

func (f *fakeStreams) AddStream(cfg *nats.StreamConfig, _ ...nats.JSOpt) (*nats.StreamInfo, error) {
	if err := f.failAdd[cfg.Name]; err != nil {
		return nil, err
	}
	if _, ok := f.streams[cfg.Name]; ok {
		return nil, errors.New("stream name already in use")
	}
	if f.overlaps(cfg) {
		return nil, errors.New("subjects overlap with an existing stream")
	}
	copied := *cfg
	f.streams[cfg.Name] = &copied
	return &nats.StreamInfo{Config: copied}, nil
}

func (f *fakeStreams) UpdateStream(cfg *nats.StreamConfig, _ ...nats.JSOpt) (*nats.StreamInfo, error) {
	if err := f.failUpd[cfg.Name]; err != nil {
		return nil, err
	}
	if _, ok := f.streams[cfg.Name]; !ok {
		return nil, nats.ErrStreamNotFound
	}
	if f.overlaps(cfg) {
		return nil, errors.New("subjects overlap with an existing stream")
	}
	copied := *cfg
	f.streams[cfg.Name] = &copied
	f.updateLog = append(f.updateLog, cfg.Name+":"+strings.Join(cfg.Subjects, ","))
	return &nats.StreamInfo{Config: copied}, nil
}

var notifyStream = NotificationStream{Name: "truckmoov_notifications", Replicas: 3, MaxBytes: DefaultNotificationStreamBytes}

func captured(subjects []string, subject string) bool {
	for _, s := range subjects {
		if subjectsOverlap(s, subject) {
			return true
		}
	}
	return false
}

// Every subject a service may publish per gitops nats.conf.
var publishedSubjects = []string{
	"tm.system.access.changed", "tm.system.access.refused", "tm.t1.wallet.balance.low",
	"tm.t1.alert.raised", "tm.t1.spending.limit.reached", "tm.t1.support_ticket.raised",
	"tm.t1.mailbox.updated", "tm.system.settings.changed", "tm.t1.tenant.terminated",
	"tm.t1.tenant.suspended", "tm.t1.tenant.assets.restored", "tm.t1.sim.changed",
	"tm.t1.activity.logged", "tm.t1.alert.triggered", "tm.t1.compliance.documents.expiring",
	"tm.t1.device.identity.changed", "tm.t1.device.verification.verified", "tm.t1.waybill.captured",
	"tm.t1.tracking.counts", "tm.t1.tracking.owner_counts", "tm.t1.vehicle.owner.assigned",
	"tm.t1.report.daily", "tm.t1.vehicle.geofence.entered", "tm.t1.job.status.changed",
	"tm.t1.job.offer.created", "tm.t1.driver.job.instruction", "tm.t1.message.delivery.updated",
	"tm.system.dlq.tm.t1.notification.send", "tm.system.messaging.message.created",
	"tm.t1.vehicle.location.updated", "tm.t1.device.heartbeat.received", "tm.t1.vehicle.road.matched",
	"tm.system.messaging.send.requested", "tm.t1.fleet.device.updated", "tm.t1.vehicle.alarm.raised",
}

func TestSplitMainSubjectsCoverEverythingButNotifications(t *testing.T) {
	subjects := splitMainSubjects(nil)
	for _, subject := range publishedSubjects {
		if !captured(subjects, subject) {
			t.Errorf("main stream no longer captures %s", subject)
		}
	}
	for _, subject := range subjects {
		if subjectsOverlap(subject, NotificationSubjects) {
			t.Errorf("main stream subject %s overlaps %s", subject, NotificationSubjects)
		}
	}
	if !isSplit(subjects) || isSplit([]string{legacyMainSubject}) {
		t.Fatal("isSplit misreads subjects")
	}
}

func TestSplitMainSubjectsKeepsNewerDomains(t *testing.T) {
	subjects := splitMainSubjects([]string{"tm.*.invoice.>", legacyMainSubject, "tm.*.notification.>"})
	if !captured(subjects, "tm.t1.invoice.created") {
		t.Fatal("a domain added by a newer release was dropped")
	}
	if captured(subjects, "tm.t1.notification.send") {
		t.Fatal("notification subjects must not return to the main stream")
	}
}

func TestNotificationStreamConfig(t *testing.T) {
	cfg := buildNotificationStreamConfig(notifyStream)
	if cfg.Retention != nats.WorkQueuePolicy || cfg.Discard != nats.DiscardNew || cfg.Replicas != 3 || cfg.Storage != nats.FileStorage {
		t.Fatalf("unexpected config %+v", cfg)
	}
	if len(cfg.Subjects) != 1 || cfg.Subjects[0] != NotificationSubjects {
		t.Fatalf("unexpected subjects %v", cfg.Subjects)
	}
	if !IsNotificationSubject("tm.t1.notification.send") || IsNotificationSubject("tm.system.dlq.tm.t1.notification.send") {
		t.Fatal("IsNotificationSubject misreads subjects")
	}
}

func TestWithNotificationStreamDefaults(t *testing.T) {
	bus := &natsEventBus{}
	WithNotificationStream(NotificationStream{Name: "notify streams"})(bus)
	if bus.notification.Name != "notify_streams" || bus.notification.Replicas != 1 || bus.notification.MaxBytes != DefaultNotificationStreamBytes {
		t.Fatalf("unexpected defaults %+v", bus.notification)
	}
	off := &natsEventBus{}
	WithNotificationStream(NotificationStream{})(off)
	if off.notification.Name != "" {
		t.Fatal("empty name must leave the notification stream off")
	}
}

func TestMigrationSplitsMainThenCreatesNotificationStream(t *testing.T) {
	js := newFakeStreams()
	split, err := ensureMainStream(js, "main")
	if err != nil || split {
		t.Fatalf("fresh main stream: split=%v err=%v", split, err)
	}
	if !ensureNotificationStream(js, "main", split, notifyStream, quietLog()) {
		t.Fatal("migration failed")
	}
	if !isSplit(js.streams["main"].Subjects) {
		t.Fatal("main stream still captures notifications")
	}
	if js.streams[notifyStream.Name].Replicas != 3 {
		t.Fatal("notification stream not replicated")
	}

	// Restarts of any service keep the split.
	split, err = ensureMainStream(js, "main")
	if err != nil || !split {
		t.Fatalf("restart: split=%v err=%v", split, err)
	}
	if !ensureNotificationStream(js, "main", split, notifyStream, quietLog()) {
		t.Fatal("restart lost the notification stream")
	}
}

func TestNotificationStreamFailureRevertsMain(t *testing.T) {
	js := newFakeStreams()
	js.failAdd[notifyStream.Name] = errors.New("insufficient resources")
	split, _ := ensureMainStream(js, "main")
	if ensureNotificationStream(js, "main", split, notifyStream, quietLog()) {
		t.Fatal("expected the notification stream to be off")
	}
	if isSplit(js.streams["main"].Subjects) {
		t.Fatal("main stream must capture notifications again")
	}
}

func TestReplicaUpdateFailureKeepsNotificationStream(t *testing.T) {
	js := newFakeStreams()
	split, _ := ensureMainStream(js, "main")
	ensureNotificationStream(js, "main", split, NotificationStream{Name: notifyStream.Name, Replicas: 1, MaxBytes: DefaultNotificationStreamBytes}, quietLog())
	js.failUpd[notifyStream.Name] = errors.New("insufficient resources")
	split, _ = ensureMainStream(js, "main")
	if !ensureNotificationStream(js, "main", split, notifyStream, quietLog()) {
		t.Fatal("a refused replica change must keep the existing stream")
	}
}

func TestMainStreamRecreatedAfterSplit(t *testing.T) {
	js := newFakeStreams()
	js.streams[notifyStream.Name] = buildNotificationStreamConfig(notifyStream)
	split, err := ensureMainStream(js, "main")
	if err != nil || !split {
		t.Fatalf("recreate: split=%v err=%v", split, err)
	}
}
