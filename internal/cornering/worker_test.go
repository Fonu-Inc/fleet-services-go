package cornering

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"

	"github.com/truckmoov/services-go/pkg/eventbus"
	"github.com/truckmoov/services-go/pkg/valhalla"
)

type matcherFunc func(ctx context.Context, trace []valhalla.TracePoint) (valhalla.TurnTrace, error)

func (f matcherFunc) TraceTurn(ctx context.Context, trace []valhalla.TracePoint) (valhalla.TurnTrace, error) {
	return f(ctx, trace)
}

type recordingPublisher struct {
	mu   sync.Mutex
	sent []eventbus.EventEnvelope
	subs []string
}

func (p *recordingPublisher) Publish(_ context.Context, subject string, e eventbus.EventEnvelope) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent = append(p.sent, e)
	p.subs = append(p.subs, subject)
	return nil
}

func (p *recordingPublisher) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.sent)
}

const testSecret = "test-secret"

func testConfig() Config {
	return Config{
		Partitions: 1, Shards: 2, ShardQueue: 64, Trigger: testTrigger, Detect: testDetect,
		IdleEvict: time.Minute, QueueSize: 4, Concurrency: 2, RequestTimeout: time.Second,
		SigningSecret: testSecret, VerifySignatures: true,
	}
}

func newTestWorker(t *testing.T, cfg Config, m Matcher, pub Publisher) (*Worker, *Metrics) {
	t.Helper()
	metrics := NewMetrics(prometheus.NewRegistry())
	w, err := NewWorker(cfg, m, pub, metrics, slog.New(slog.NewTextHandler(io.Discard, nil)), func() string { return "evt-1" })
	if err != nil {
		t.Fatal(err)
	}
	w.now = func() time.Time { return t0.Add(time.Minute) }
	return w, metrics
}

func signedLocation(t *testing.T, tenant, vehicle string, f Fix, sign bool) (string, []byte) {
	t.Helper()
	subject := "tm." + tenant + ".vehicle.location.updated"
	e := eventbus.EventEnvelope{
		ID: fmt.Sprintf("loc-%d", f.Time.UnixNano()), Type: "vehicle.location.updated", Version: 1,
		OccurredAt: f.Time, TenantID: tenant,
		Data: map[string]any{
			"vehicle_id": vehicle, "device_id": "d1", "lat": f.Lat, "lng": f.Lon,
			"speed_kph": f.SpeedKPH, "heading": f.Heading, "fix_time": f.Time.Format(time.RFC3339Nano),
		},
	}
	if sign {
		sig, err := eventbus.BusSignature(testSecret, subject, e)
		if err != nil {
			t.Fatal(err)
		}
		e.BusSignature = sig
	}
	raw, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	return subject, raw
}

func value(c prometheus.Collector) float64 {
	ch := make(chan prometheus.Metric, 1)
	c.Collect(ch)
	var m dto.Metric
	if err := (<-ch).Write(&m); err != nil {
		return -1
	}
	if m.Counter != nil {
		return m.Counter.GetValue()
	}
	return m.Gauge.GetValue()
}

func runWorker(t *testing.T, w *Worker) context.CancelFunc {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		w.Run(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return cancel
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestWorkerPublishesADetectionForAHarshBend(t *testing.T) {
	shape := curveRoad(40)
	edges := []edgeSpec{{from: 0, to: len(shape) - 1, roadClass: "primary"}}
	matcher := matcherFunc(func(_ context.Context, trace []valhalla.TracePoint) (valhalla.TurnTrace, error) {
		fixes := make([]Fix, len(trace))
		for i, p := range trace {
			fixes[i] = Fix{Lat: p.Lat, Lon: p.Lon}
		}
		return traceFor(shape, edges, fixes), nil
	})
	pub := &recordingPublisher{}
	w, metrics := newTestWorker(t, testConfig(), matcher, pub)
	runWorker(t, w)

	for _, f := range drive(shape, 50, 0) {
		subject, raw := signedLocation(t, "t1", "v1", f, true)
		w.Ingest(context.Background(), subject, raw)
	}
	waitFor(t, "detection", func() bool { return pub.count() == 1 })
	if pub.subs[0] != "tm.t1.vehicle.cornering.detected" {
		t.Fatalf("subject %s", pub.subs[0])
	}
	data := pub.sent[0].Data
	if data["method"] != "curve" || data["vehicle_id"] != "v1" || data["lateral_g"].(float64) < 0.4 {
		t.Fatalf("payload %+v", data)
	}
	if got := value(metrics.detections.WithLabelValues("curve")); got != 1 {
		t.Fatalf("detections metric %v", got)
	}
}

func TestWorkerSkipsForgedStaleAndForeignFixes(t *testing.T) {
	never := matcherFunc(func(context.Context, []valhalla.TracePoint) (valhalla.TurnTrace, error) {
		t.Error("nothing should reach Valhalla")
		return valhalla.TurnTrace{}, nil
	})
	cfg := testConfig()
	cfg.MaxFixAge = 30 * time.Second
	cfg.Partitions = 2
	w, metrics := newTestWorker(t, cfg, never, &recordingPublisher{})

	foreign := ""
	for i := 0; foreign == ""; i++ {
		if id := fmt.Sprintf("v%d", i); !w.Owns("t1", id) {
			foreign = id
		}
	}
	owned := ""
	for i := 0; owned == ""; i++ {
		if id := fmt.Sprintf("v%d", i); w.Owns("t1", id) {
			owned = id
		}
	}
	fresh := fixAt(10, origin, 40)
	subject, raw := signedLocation(t, "t1", foreign, fresh, true)
	w.Ingest(context.Background(), subject, raw)
	subject, raw = signedLocation(t, "t1", owned, fresh, false)
	w.Ingest(context.Background(), subject, raw)
	subject, raw = signedLocation(t, "t1", owned, fixAt(0, origin, 40), true)
	w.Ingest(context.Background(), subject, raw)
	w.Ingest(context.Background(), subject, []byte("{"))

	for result, want := range map[string]float64{"other_partition": 1, "rejected": 1, "stale": 1, "invalid": 1, "owned": 0} {
		if got := value(metrics.fixes.WithLabelValues(result)); got != want {
			t.Fatalf("%s = %v, want %v", result, got, want)
		}
	}
}

func TestWorkerDropsTurnsWhenValhallaIsBehind(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 64)
	slow := matcherFunc(func(ctx context.Context, _ []valhalla.TracePoint) (valhalla.TurnTrace, error) {
		started <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return valhalla.TurnTrace{}, valhalla.ErrNoMatch
	})
	cfg := testConfig()
	cfg.QueueSize, cfg.Concurrency, cfg.RequestTimeout = 1, 1, 10*time.Second
	w, metrics := newTestWorker(t, cfg, slow, &recordingPublisher{})
	runWorker(t, w)

	shape := curveRoad(40)
	const vehicles = 20
	send := func(v int) {
		for _, f := range drive(shape, 50, 0) {
			subject, raw := signedLocation(t, "t1", fmt.Sprintf("veh-%d", v), f, true)
			w.Ingest(context.Background(), subject, raw)
		}
	}
	send(0)
	<-started
	start := time.Now()
	for v := 1; v < vehicles; v++ {
		send(v)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("ingest must not wait on Valhalla, took %v", elapsed)
	}
	waitFor(t, "turns", func() bool { return value(metrics.triggers) == vehicles })
	dropped := value(metrics.dropped.WithLabelValues("queue_full"))
	// One call in flight and one waiting in the queue; every other turn is dropped, not queued.
	if dropped != vehicles-2 {
		t.Fatalf("dropped %v of %d turns, want %d", dropped, vehicles, vehicles-2)
	}
	close(release)
}

func TestWorkerCountsTimeouts(t *testing.T) {
	hang := matcherFunc(func(ctx context.Context, _ []valhalla.TracePoint) (valhalla.TurnTrace, error) {
		<-ctx.Done()
		return valhalla.TurnTrace{}, ctx.Err()
	})
	cfg := testConfig()
	cfg.RequestTimeout = 20 * time.Millisecond
	w, metrics := newTestWorker(t, cfg, hang, &recordingPublisher{})
	w.now = time.Now
	runWorker(t, w)
	for _, f := range drive(curveRoad(40), 50, 0) {
		f.Time = time.Now()
		subject, raw := signedLocation(t, "t1", "v1", f, true)
		w.Ingest(context.Background(), subject, raw)
		time.Sleep(time.Millisecond)
	}
	waitFor(t, "timeout", func() bool { return value(metrics.requests.WithLabelValues("timeout")) == 1 })
}

func TestWorkerRefusesUnknownPartition(t *testing.T) {
	if _, err := NewWorker(Config{Partitions: 2, Partition: 2, Shards: 1, QueueSize: 1, Concurrency: 1, Trigger: testTrigger}, nil, nil, nil, nil, nil); err == nil {
		t.Fatal("a partition past the count must be refused")
	}
}
