package cornering

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/truckmoov/services-go/pkg/eventbus"
	"github.com/truckmoov/services-go/pkg/valhalla"
)

type Matcher interface {
	TraceTurn(ctx context.Context, trace []valhalla.TracePoint) (valhalla.TurnTrace, error)
}

type Publisher interface {
	Publish(ctx context.Context, subject string, envelope eventbus.EventEnvelope) error
}

type Config struct {
	// Partition of Partitions this worker owns; vehicles are spread by jump consistent hash.
	Partitions int
	Partition  int
	// Shards are goroutines inside the worker, each owning a slice of its vehicles' windows.
	Shards     int
	ShardQueue int
	Trigger    TriggerConfig
	Detect     DetectConfig
	// Fixes older than this are skipped, so a worker that fell behind catches up instead of replaying.
	MaxFixAge      time.Duration
	MaxAccuracyM   float64
	IdleEvict      time.Duration
	QueueSize      int
	Concurrency    int
	RequestTimeout time.Duration
	SigningSecret  string
	AcceptUnsigned bool
	// VerifySignatures is off only in the load test, which measures the pipeline without the HMAC.
	VerifySignatures bool
}

type Worker struct {
	cfg     Config
	matcher Matcher
	pub     Publisher
	metrics *Metrics
	log     *slog.Logger
	newID   func() string
	now     func() time.Time

	shards []chan Fix
	queue  chan *TurnRequest
	wg     sync.WaitGroup
}

func NewWorker(cfg Config, matcher Matcher, pub Publisher, metrics *Metrics, log *slog.Logger, newID func() string) (*Worker, error) {
	if cfg.Partitions < 1 || cfg.Partition < 0 || cfg.Partition >= cfg.Partitions {
		return nil, fmt.Errorf("partition %d is outside 0..%d", cfg.Partition, cfg.Partitions-1)
	}
	if cfg.Shards < 1 || cfg.QueueSize < 1 || cfg.Concurrency < 1 || cfg.Trigger.WindowSize < 3 {
		return nil, errors.New("shards, queue size and concurrency must be at least 1 and the window at least 3 fixes")
	}
	w := &Worker{
		cfg: cfg, matcher: matcher, pub: pub, metrics: metrics, log: log, newID: newID, now: time.Now,
		shards: make([]chan Fix, cfg.Shards),
		queue:  make(chan *TurnRequest, cfg.QueueSize),
	}
	for i := range w.shards {
		w.shards[i] = make(chan Fix, max(cfg.ShardQueue, 1))
	}
	return w, nil
}

// Run starts the shard and Valhalla goroutines; it returns once ctx ends and they have stopped.
func (w *Worker) Run(ctx context.Context) {
	for i := range w.shards {
		w.wg.Add(1)
		go func(in chan Fix) {
			defer w.wg.Done()
			w.runShard(ctx, in)
		}(w.shards[i])
	}
	for range w.cfg.Concurrency {
		w.wg.Add(1)
		go func() {
			defer w.wg.Done()
			w.runEvaluator(ctx)
		}()
	}
	<-ctx.Done()
	w.wg.Wait()
}

// Owns reports whether this worker holds the vehicle's window.
func (w *Worker) Owns(tenantID, vehicleID string) bool {
	return jumpHash(vehicleKeyHash(tenantID, vehicleID), w.cfg.Partitions) == w.cfg.Partition
}

type locationMessage struct {
	ID         string    `json:"id"`
	TenantID   string    `json:"tenant_id"`
	OccurredAt time.Time `json:"occurred_at"`
	Data       struct {
		VehicleID string   `json:"vehicle_id"`
		DeviceID  string   `json:"device_id"`
		Lat       *float64 `json:"lat"`
		Lng       *float64 `json:"lng"`
		SpeedKPH  *float64 `json:"speed_kph"`
		Heading   *float64 `json:"heading"`
		AccuracyM *float64 `json:"accuracy_m"`
		FixTime   string   `json:"fix_time"`
	} `json:"data"`
}

// Ingest takes one raw vehicle.location.updated message. It is safe to call from many goroutines;
// a vehicle's fixes may arrive out of order and the window sorts them. Only owned messages pay for the
// signature check.
func (w *Worker) Ingest(ctx context.Context, subject string, raw []byte) {
	var msg locationMessage
	if err := json.Unmarshal(raw, &msg); err != nil || msg.Data.VehicleID == "" || msg.Data.Lat == nil || msg.Data.Lng == nil {
		w.metrics.fixes.WithLabelValues("invalid").Inc()
		return
	}
	if !w.Owns(msg.TenantID, msg.Data.VehicleID) {
		w.metrics.fixes.WithLabelValues("other_partition").Inc()
		return
	}
	at := msg.OccurredAt
	if t, err := time.Parse(time.RFC3339Nano, msg.Data.FixTime); err == nil {
		at = t
	}
	now := w.now()
	if w.cfg.MaxFixAge > 0 && now.Sub(at) > w.cfg.MaxFixAge {
		w.metrics.fixes.WithLabelValues("stale").Inc()
		return
	}
	if msg.Data.AccuracyM != nil && w.cfg.MaxAccuracyM > 0 && *msg.Data.AccuracyM > w.cfg.MaxAccuracyM {
		w.metrics.fixes.WithLabelValues("inaccurate").Inc()
		return
	}
	if w.cfg.VerifySignatures {
		var envelope eventbus.EventEnvelope
		if err := json.Unmarshal(raw, &envelope); err != nil {
			w.metrics.fixes.WithLabelValues("invalid").Inc()
			return
		}
		envelope.Subject = subject
		if err := eventbus.VerifyBus(w.cfg.SigningSecret, envelope, eventbus.VerifyOptions{AcceptUnsigned: w.cfg.AcceptUnsigned}); err != nil {
			w.metrics.fixes.WithLabelValues("rejected").Inc()
			return
		}
	}
	fix := Fix{
		EventID: msg.ID, TenantID: msg.TenantID, VehicleID: msg.Data.VehicleID, DeviceID: msg.Data.DeviceID,
		Time: at, Lat: *msg.Data.Lat, Lon: *msg.Data.Lng, ReceivedAt: now,
	}
	if s := msg.Data.SpeedKPH; s != nil && *s >= 0 && !math.IsNaN(*s) {
		fix.SpeedKPH, fix.HasSpeed = *s, true
	}
	if h := msg.Data.Heading; h != nil && *h >= 0 && *h <= 360 {
		fix.Heading, fix.HasHeading = *h, true
	}
	w.metrics.fixes.WithLabelValues("owned").Inc()
	shard := w.shards[vehicleKeyHash(fix.TenantID, fix.VehicleID)%uint64(len(w.shards))]
	select {
	case shard <- fix:
	case <-ctx.Done():
	}
}

func (w *Worker) runShard(ctx context.Context, in chan Fix) {
	windows := map[string]*window{}
	evict := time.NewTicker(max(w.cfg.IdleEvict/4, time.Second))
	defer evict.Stop()
	for {
		select {
		case <-ctx.Done():
			w.metrics.vehicles.Sub(float64(len(windows)))
			return
		case <-evict.C:
			cutoff := w.now().Add(-w.cfg.IdleEvict)
			for key, win := range windows {
				if win.lastSeen.Before(cutoff) {
					delete(windows, key)
					w.metrics.vehicles.Dec()
				}
			}
		case fix := <-in:
			key := fix.TenantID + "\x00" + fix.VehicleID
			win := windows[key]
			if win == nil {
				win = &window{fixes: make([]Fix, 0, w.cfg.Trigger.WindowSize+1)}
				windows[key] = win
				w.metrics.vehicles.Inc()
			}
			win.lastSeen = fix.ReceivedAt
			req := win.add(fix, w.cfg.Trigger)
			if req == nil {
				continue
			}
			w.metrics.triggers.Inc()
			req.QueuedAt = w.now()
			// Never wait for a Valhalla slot: a full queue means the worker is behind, and an old turn is worth less than keeping up.
			select {
			case w.queue <- req:
				w.metrics.queueDepth.Set(float64(len(w.queue)))
			default:
				w.metrics.dropped.WithLabelValues("queue_full").Inc()
			}
		}
	}
}

func (w *Worker) runEvaluator(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case req := <-w.queue:
			w.metrics.queueDepth.Set(float64(len(w.queue)))
			// Waiting in the queue longer than a request may take means the turn is stale.
			if w.now().Sub(req.QueuedAt) > w.cfg.RequestTimeout {
				w.metrics.dropped.WithLabelValues("queue_stale").Inc()
				continue
			}
			w.evaluate(ctx, req)
		}
	}
}

func (w *Worker) evaluate(ctx context.Context, req *TurnRequest) {
	points := make([]valhalla.TracePoint, len(req.Fixes))
	for i, f := range req.Fixes {
		points[i] = valhalla.TracePoint{Lat: f.Lat, Lon: f.Lon, Time: f.Time.Unix()}
	}
	callCtx, cancel := context.WithTimeout(ctx, w.cfg.RequestTimeout)
	started := w.now()
	trace, err := w.matcher.TraceTurn(callCtx, points)
	cancel()
	w.metrics.latency.Observe(w.now().Sub(started).Seconds())
	switch {
	case errors.Is(err, valhalla.ErrNoMatch):
		w.metrics.requests.WithLabelValues("no_match").Inc()
		return
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(callCtx.Err(), context.DeadlineExceeded):
		w.metrics.requests.WithLabelValues("timeout").Inc()
		return
	case err != nil:
		w.metrics.requests.WithLabelValues("error").Inc()
		w.log.Debug("cornering_valhalla_failed", "error", err.Error())
		return
	}
	w.metrics.requests.WithLabelValues("ok").Inc()

	detection, outcome := Evaluate(*req, trace, w.cfg.Detect, w.cfg.Trigger.MinSpeedKPH)
	w.metrics.outcomes.WithLabelValues(string(outcome)).Inc()
	if outcome != OutcomeDetected {
		return
	}
	if err := w.pub.Publish(ctx, detection.Subject(), w.envelope(detection)); err != nil {
		w.metrics.publishFails.Inc()
		w.log.Warn("cornering_publish_failed", "vehicle_id", detection.VehicleID, "error", err.Error())
		return
	}
	w.metrics.detections.WithLabelValues(string(detection.Method)).Inc()
	w.metrics.endToEnd.Observe(w.now().Sub(detection.ReceivedAt).Seconds())
}

func (d Detection) Subject() string {
	return "tm." + d.TenantID + ".vehicle.cornering.detected"
}

func round(v float64, places int) float64 {
	p := math.Pow(10, float64(places))
	return math.Round(v*p) / p
}

func (w *Worker) envelope(d Detection) eventbus.EventEnvelope {
	data := map[string]any{
		"vehicle_id":      d.VehicleID,
		"device_id":       d.DeviceID,
		"fix_time":        d.At.UTC().Format(time.RFC3339Nano),
		"lat":             round(d.Lat, 6),
		"lng":             round(d.Lon, 6),
		"speed_kph":       round(d.SpeedKPH, 1),
		"lateral_g":       round(d.LateralG, 3),
		"radius_m":        round(d.RadiusM, 1),
		"turn_deg":        round(d.TurnDeg, 1),
		"method":          string(d.Method),
		"confidence":      d.Confidence,
		"road_class":      d.RoadClass,
		"window_start":    d.WindowStart.UTC().Format(time.RFC3339Nano),
		"window_end":      d.WindowEnd.UTC().Format(time.RFC3339Nano),
		"source_event_id": d.SourceEvent,
	}
	if d.RoadName != "" {
		data["road_name"] = d.RoadName
	}
	if d.WayID != 0 {
		data["way_id"] = d.WayID
	}
	return eventbus.EventEnvelope{
		ID:         w.newID(),
		Type:       "vehicle.cornering.detected",
		Version:    1,
		OccurredAt: w.now().UTC(),
		TenantID:   d.TenantID,
		Data:       data,
	}
}

func vehicleKeyHash(tenantID, vehicleID string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(strings.TrimSpace(tenantID)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strings.TrimSpace(vehicleID)))
	return h.Sum64()
}

// jumpHash is Lamping and Veach's jump consistent hash: growing from n to n+1 partitions moves only
// 1/(n+1) of vehicles, so a rescale rebuilds few windows.
func jumpHash(key uint64, buckets int) int {
	var b, j int64 = -1, 0
	for j < int64(buckets) {
		b = j
		key = key*2862933555777941757 + 1
		j = int64(float64(b+1) * (float64(int64(1)<<31) / float64((key>>33)+1)))
	}
	return int(b)
}
