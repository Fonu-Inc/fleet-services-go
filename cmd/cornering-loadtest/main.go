// Command cornering-loadtest replays synthetic trips through the cornering worker and reports
// throughput, Valhalla latency and drops. Each simulated pod reads every message, as in production.
//
//	# burst: replay everything as fast as the workers take it
//	go run ./cmd/cornering-loadtest -vehicles 10000 -fixes 40 -partitions 4
//	# steady fleet: 50k vehicles reporting every 5 s is 10k fixes/s
//	go run ./cmd/cornering-loadtest -vehicles 50000 -fixes 24 -rate 10000 -concurrency 16 -valhalla-slots 64
//	# through JetStream instead of in-process
//	docker run -d --rm --name cornering-nats -p 127.0.0.1:14222:4222 nats:2.11.17-alpine -js
//	go run ./cmd/cornering-loadtest -nats nats://127.0.0.1:14222 -vehicles 20000 -fixes 30
//	# against a local Valhalla with Nigeria tiles instead of the fake
//	go run ./cmd/cornering-loadtest -valhalla http://localhost:8002
//
// The fake Valhalla returns the trace itself as the road, so outcomes exercise the evaluator but
// detection counts say nothing about accuracy; -valhalla-slots and -valhalla-latency set its capacity.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"math"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"

	"github.com/truckmoov/services-go/internal/cornering"
	"github.com/truckmoov/services-go/pkg/eventbus"
	"github.com/truckmoov/services-go/pkg/valhalla"
)

const secret = "loadtest-secret"

type options struct {
	vehicles, fixes, partitions, shards, queue, concurrency, decoders, slots, rate int
	latency, timeout                                                               time.Duration
	natsURL, valhallaURL                                                           string
	verify                                                                         bool
	seed                                                                           uint64
}

func main() {
	var o options
	flag.IntVar(&o.vehicles, "vehicles", 10000, "vehicles driving at once")
	flag.IntVar(&o.fixes, "fixes", 40, "fixes per vehicle (5 s apart)")
	flag.IntVar(&o.partitions, "partitions", 4, "worker pods to simulate; each reads every message")
	flag.IntVar(&o.shards, "shards", 8, "window shards per pod")
	flag.IntVar(&o.queue, "queue", 256, "Valhalla queue per pod")
	flag.IntVar(&o.concurrency, "concurrency", 8, "Valhalla calls in flight per pod")
	flag.IntVar(&o.decoders, "decoders", 4, "decode goroutines per pod")
	flag.IntVar(&o.rate, "rate", 0, "fleet fixes per second to replay at; 0 replays as fast as the workers take them")
	flag.IntVar(&o.slots, "valhalla-slots", 32, "requests the fake Valhalla serves at once (its capacity)")
	flag.DurationVar(&o.latency, "valhalla-latency", 25*time.Millisecond, "fake Valhalla service time per request")
	flag.DurationVar(&o.timeout, "timeout", 2*time.Second, "Valhalla request timeout")
	flag.StringVar(&o.natsURL, "nats", "", "JetStream URL; empty feeds the workers in-process")
	flag.StringVar(&o.valhallaURL, "valhalla", "", "a real Valhalla to call instead of the fake")
	flag.BoolVar(&o.verify, "verify", true, "sign events and verify them, as in production")
	flag.Uint64Var(&o.seed, "seed", 1, "trip generator seed")
	flag.Parse()

	if err := run(o); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(o options) error {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	valhallaURL := o.valhallaURL
	if valhallaURL == "" {
		fake := httptest.NewServer(fakeValhalla(o.slots, o.latency))
		defer fake.Close()
		valhallaURL = fake.URL
	}

	start := time.Now()
	subjects, messages := buildTrips(o)
	fmt.Printf("generated %d messages for %d vehicles in %v\n", len(messages), o.vehicles, time.Since(start).Round(time.Millisecond))

	transport := &http.Transport{MaxIdleConnsPerHost: o.concurrency * o.partitions, MaxConnsPerHost: 0}
	client := valhalla.NewClient(valhallaURL, &http.Client{Timeout: o.timeout, Transport: transport})
	matcher := &timedMatcher{next: client}
	pub := &countingPublisher{}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pods := make([]*pod, o.partitions)
	var running sync.WaitGroup
	for p := range pods {
		registry := prometheus.NewRegistry()
		w, err := cornering.NewWorker(workerConfig(o, p), matcher, pub, cornering.NewMetrics(registry), log, func() string { return "evt" })
		if err != nil {
			return err
		}
		pods[p] = &pod{worker: w, registry: registry}
		running.Add(1)
		go func() {
			defer running.Done()
			w.Run(ctx)
		}()
	}

	var cpuBefore = cpuTime()
	start = time.Now()
	if o.natsURL == "" {
		feedInProcess(ctx, o, pods, subjects, messages)
	} else if err := feedNATS(ctx, o, pods, subjects, messages, log); err != nil {
		return err
	}
	ingested := time.Since(start)
	waitIdle(pods, matcher, 30*time.Second)
	total := time.Since(start)
	cpu := cpuTime() - cpuBefore

	report(o, pods, matcher, pub, len(messages), ingested, total, cpu)
	cancel()
	running.Wait()
	return nil
}

func workerConfig(o options, partition int) cornering.Config {
	return cornering.Config{
		Partitions: o.partitions, Partition: partition, Shards: o.shards, ShardQueue: 1024,
		Trigger: cornering.TriggerConfig{WindowSize: 8, MinTurnDeg: 25, MinSpeedKPH: 15, MaxExtensions: 3, MaxGap: 30 * time.Second},
		Detect: cornering.DetectConfig{
			MinLateralG: 0.3, MinConfidence: 0.4, JunctionTightRadiusM: 12, JunctionRadiusM: 20,
			MinCurveRadiusM: 8, MinArcM: 15, MinRoadTurnDeg: 20,
		},
		IdleEvict: 10 * time.Minute, QueueSize: o.queue, Concurrency: o.concurrency, RequestTimeout: o.timeout,
		SigningSecret: secret, VerifySignatures: o.verify,
	}
}

type pod struct {
	worker   *cornering.Worker
	registry *prometheus.Registry
}

func feedInProcess(ctx context.Context, o options, pods []*pod, subjects []string, messages [][]byte) {
	// Paced runs feed 20 slices a second, so turns reach Valhalla spread out as real reports are.
	round := len(messages)
	if o.rate > 0 {
		round = max(1, o.rate/20)
	}
	interval := time.Duration(float64(time.Second) * float64(round) / float64(max(o.rate, 1)))
	next := time.Now()
	for from := 0; from < len(messages); from += round {
		to := min(from+round, len(messages))
		var wg sync.WaitGroup
		for _, p := range pods {
			for d := range o.decoders {
				wg.Add(1)
				go func() {
					defer wg.Done()
					// Decoders stripe the stream as the consumer's goroutines do; the window re-sorts late fixes.
					for i := from + d; i < to; i += o.decoders {
						p.worker.Ingest(ctx, subjects[i], messages[i])
					}
				}()
			}
		}
		wg.Wait()
		if o.rate > 0 {
			next = next.Add(interval)
			time.Sleep(time.Until(next))
		}
	}
}

func feedNATS(ctx context.Context, o options, pods []*pod, subjects []string, messages [][]byte, log *slog.Logger) error {
	bus, err := eventbus.New(ctx, o.natsURL, "truckmoov_events", eventbus.Credentials{}, log)
	if err != nil {
		return err
	}
	defer func() { _ = bus.Close() }()
	js := bus.(eventbus.JetStreamer).JetStream()
	for p := range pods {
		_ = js.DeleteConsumer("truckmoov_events", cornering.DurableName(p))
	}
	for p, pd := range pods {
		go func() {
			cfg := cornering.ConsumerConfig{Stream: "truckmoov_events", Durable: cornering.DurableName(p), BatchSize: 512, Decoders: o.decoders}
			if err := cornering.Consume(ctx, js, cfg, pd.worker, log); err != nil {
				fmt.Fprintln(os.Stderr, "consume:", err)
			}
		}()
	}
	time.Sleep(time.Second)

	pubStart := time.Now()
	nc, err := nats.Connect(o.natsURL)
	if err != nil {
		return err
	}
	defer nc.Close()
	pjs, err := nc.JetStream(nats.PublishAsyncMaxPending(8192))
	if err != nil {
		return err
	}
	for i := range messages {
		if _, err := pjs.PublishAsync(subjects[i], messages[i]); err != nil {
			return err
		}
		if o.rate > 0 && (i+1)%max(1, o.rate/20) == 0 {
			time.Sleep(time.Until(pubStart.Add(time.Duration(float64(time.Second) * float64(i+1) / float64(o.rate)))))
		}
	}
	<-pjs.PublishAsyncComplete()
	fmt.Printf("published %d messages to JetStream in %v (%.0f msg/s)\n", len(messages), time.Since(pubStart).Round(time.Millisecond),
		float64(len(messages))/time.Since(pubStart).Seconds())

	deadline := time.Now().Add(5 * time.Minute)
	for time.Now().Before(deadline) {
		done := true
		for _, p := range pods {
			if sumMetric(p.registry, "cornering_fixes_total", "") < float64(len(messages)) {
				done = false
			}
		}
		if done {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return fmt.Errorf("consumers did not read every message within 5 minutes")
}

func waitIdle(pods []*pod, m *timedMatcher, limit time.Duration) {
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		busy := m.inflight.Load() > 0
		for _, p := range pods {
			if sumMetric(p.registry, "cornering_queue_depth", "") > 0 {
				busy = true
			}
		}
		if !busy {
			time.Sleep(50 * time.Millisecond)
			if m.inflight.Load() == 0 {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type timedMatcher struct {
	next     cornering.Matcher
	inflight atomic.Int64
	mu       sync.Mutex
	samples  []time.Duration
}

func (m *timedMatcher) TraceTurn(ctx context.Context, trace []valhalla.TracePoint) (valhalla.TurnTrace, error) {
	m.inflight.Add(1)
	defer m.inflight.Add(-1)
	started := time.Now()
	out, err := m.next.TraceTurn(ctx, trace)
	m.mu.Lock()
	m.samples = append(m.samples, time.Since(started))
	m.mu.Unlock()
	return out, err
}

type countingPublisher struct{ n atomic.Int64 }

func (p *countingPublisher) Publish(context.Context, string, eventbus.EventEnvelope) error {
	p.n.Add(1)
	return nil
}

// fakeValhalla answers like trace_attributes with the trace itself as the road: one edge per hop,
// matched exactly. It holds a fixed number of requests at once, so overload queues as a real one does.
func fakeValhalla(slots int, latency time.Duration) http.Handler {
	sem := make(chan struct{}, slots)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Shape []valhalla.TracePoint `json:"shape"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Shape) < 2 {
			http.Error(w, `{"error_code":171}`, http.StatusBadRequest)
			return
		}
		select {
		case sem <- struct{}{}:
		case <-r.Context().Done():
			return
		}
		time.Sleep(latency)
		<-sem
		pts := make([]valhalla.LatLon, len(req.Shape))
		for i, p := range req.Shape {
			pts[i] = valhalla.LatLon{Lat: p.Lat, Lon: p.Lon}
		}
		out := valhalla.TurnTrace{Shape: valhalla.EncodePolyline6(pts)}
		for i := 0; i+1 < len(pts); i++ {
			h := bearing(pts[i], pts[i+1])
			out.Edges = append(out.Edges, valhalla.TurnEdge{RoadClass: "primary", BeginShapeIndex: i, EndShapeIndex: i + 1, BeginHeading: h, EndHeading: h, WayID: int64(i + 1)})
		}
		for i := range pts {
			edge := min(i, len(pts)-2)
			along := 0.0
			if i == len(pts)-1 {
				along = 1
			}
			out.MatchedPoints = append(out.MatchedPoints, valhalla.TurnMatchedPoint{Lat: pts[i].Lat, Lon: pts[i].Lon, Type: "matched", EdgeIndex: &edge, DistanceAlongEdge: along})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})
}

func bearing(a, b valhalla.LatLon) float64 {
	la1, la2 := a.Lat*math.Pi/180, b.Lat*math.Pi/180
	dl := (b.Lon - a.Lon) * math.Pi / 180
	y := math.Sin(dl) * math.Cos(la2)
	x := math.Cos(la1)*math.Sin(la2) - math.Sin(la1)*math.Cos(la2)*math.Cos(dl)
	return math.Mod(math.Atan2(y, x)*180/math.Pi+360, 360)
}

// buildTrips drives every vehicle along straights joined by junction turns, bends and roundabouts,
// reporting every 5 s with a few metres of GPS noise, and orders the messages as the fleet reports them.
func buildTrips(o options) ([]string, [][]byte) {
	rng := rand.New(rand.NewPCG(o.seed, 7))
	t0 := time.Now().UTC().Truncate(time.Second)
	subjects := make([]string, 0, o.vehicles*o.fixes)
	messages := make([][]byte, 0, o.vehicles*o.fixes)
	trips := make([][]fix, o.vehicles)
	for v := range trips {
		trips[v] = trip(rng, o.fixes)
	}
	for step := range o.fixes {
		for v, t := range trips {
			tenant := fmt.Sprintf("tenant%d", v%50)
			f := t[step]
			e := eventbus.EventEnvelope{
				ID: fmt.Sprintf("loc-%d-%d", v, step), Type: "vehicle.location.updated", Version: 1,
				OccurredAt: t0.Add(time.Duration(step) * 5 * time.Second), TenantID: tenant,
				Data: map[string]any{
					"vehicle_id": fmt.Sprintf("veh-%06d", v), "device_id": fmt.Sprintf("dev-%06d", v), "imei": "860000000000000",
					"lat": f.lat, "lng": f.lon, "speed_kph": math.Round(f.kph*10) / 10, "heading": math.Round(f.heading),
					"accuracy_m": nil, "fix_time": t0.Add(time.Duration(step) * 5 * time.Second).Format(time.RFC3339), "protocol": "gt06",
				},
			}
			subject := "tm." + tenant + ".vehicle.location.updated"
			if o.verify {
				e.BusSignature, _ = eventbus.BusSignature(secret, subject, e)
			}
			raw, _ := json.Marshal(e)
			subjects = append(subjects, subject)
			messages = append(messages, raw)
		}
	}
	return subjects, messages
}

type fix struct{ lat, lon, kph, heading float64 }

func trip(rng *rand.Rand, n int) []fix {
	lat, lon := 6.45+rng.Float64()*0.2, 3.25+rng.Float64()*0.35
	heading := rng.Float64() * 360
	out := make([]fix, 0, n)
	move := func(dist float64) {
		r := dist / 6371008.8
		la, h := lat*math.Pi/180, heading*math.Pi/180
		la2 := math.Asin(math.Sin(la)*math.Cos(r) + math.Cos(la)*math.Sin(r)*math.Cos(h))
		lon += math.Atan2(math.Sin(h)*math.Sin(r)*math.Cos(la), math.Cos(r)-math.Sin(la)*math.Sin(la2)) * 180 / math.Pi
		lat = la2 * 180 / math.Pi
	}
	emit := func(kph float64) {
		noise := func() float64 { return (rng.Float64() - 0.5) * 6 / 111320 }
		out = append(out, fix{lat: lat + noise(), lon: lon + noise(), kph: kph, heading: math.Mod(heading+(rng.Float64()-0.5)*6+360, 360)})
	}
	for len(out) < n {
		kph := 30 + rng.Float64()*50
		for range 3 + rng.IntN(5) {
			if len(out) == n {
				break
			}
			move(kph / 3.6 * 5)
			emit(kph)
		}
		// A turn: radius and speed vary so some are harsh and most are not.
		var radius, turn float64
		switch rng.IntN(3) {
		case 0:
			radius, turn, kph = 12, 90, 15+rng.Float64()*30
		case 1:
			radius, turn, kph = 30+rng.Float64()*170, 40+rng.Float64()*80, 30+rng.Float64()*50
		default:
			radius, turn, kph = 15+rng.Float64()*15, 180+rng.Float64()*90, 20+rng.Float64()*25
		}
		if rng.IntN(2) == 0 {
			turn = -turn
		}
		step := kph / 3.6 * 5
		arc := math.Abs(turn) * math.Pi / 180 * radius
		for done := 0.0; done < arc && len(out) < n; done += step {
			chunk := math.Min(step, arc-done)
			heading = math.Mod(heading+turn*chunk/arc+360, 360)
			move(chunk)
			emit(kph)
		}
	}
	return out
}

func sumMetric(g prometheus.Gatherer, name, label string) float64 {
	families, _ := g.Gather()
	total := 0.0
	for _, f := range families {
		if f.GetName() != name {
			continue
		}
		for _, m := range f.Metric {
			if label != "" && !hasLabel(m, label) {
				continue
			}
			switch {
			case m.Counter != nil:
				total += m.Counter.GetValue()
			case m.Gauge != nil:
				total += m.Gauge.GetValue()
			case m.Histogram != nil:
				total += float64(m.Histogram.GetSampleCount())
			}
		}
	}
	return total
}

func hasLabel(m *dto.Metric, pair string) bool {
	k, v, _ := strings.Cut(pair, "=")
	for _, l := range m.Label {
		if l.GetName() == k && l.GetValue() == v {
			return true
		}
	}
	return false
}

func report(o options, pods []*pod, m *timedMatcher, pub *countingPublisher, messages int, ingested, total, cpu time.Duration) {
	sum := func(name, label string) float64 {
		t := 0.0
		for _, p := range pods {
			t += sumMetric(p.registry, name, label)
		}
		return t
	}
	mode := "in-process"
	if o.natsURL != "" {
		mode = "JetStream " + o.natsURL
	}
	fmt.Printf("\nmode %s, %d pods x (%d shards, %d decoders, queue %d, %d Valhalla calls), fake Valhalla %d slots x %v, verify=%v, GOMAXPROCS=%d\n",
		mode, o.partitions, o.shards, o.decoders, o.queue, o.concurrency, o.slots, o.latency, o.verify, runtime.GOMAXPROCS(0))
	fmt.Printf("messages            %d (each pod reads all %d)\n", messages, messages)
	fmt.Printf("ingest wall time    %v  -> %.0f msg/s per pod, %.0f fleet fixes/s\n", ingested.Round(time.Millisecond),
		float64(messages)/ingested.Seconds(), float64(messages)/ingested.Seconds())
	fmt.Printf("drained after       %v, CPU %v (%.1f µs CPU per message per pod)\n", total.Round(time.Millisecond), cpu.Round(time.Millisecond),
		float64(cpu.Microseconds())/float64(messages*len(pods)))
	fmt.Printf("fixes owned         %.0f (other partitions %.0f, rejected %.0f, invalid %.0f)\n",
		sum("cornering_fixes_total", "result=owned"), sum("cornering_fixes_total", "result=other_partition"),
		sum("cornering_fixes_total", "result=rejected"), sum("cornering_fixes_total", "result=invalid"))
	turns := sum("cornering_turns_total", "")
	fmt.Printf("turns               %.0f (%.2f%% of fixes)\n", turns, 100*turns/float64(messages))
	fmt.Printf("dropped             queue_full %.0f, queue_stale %.0f\n", sum("cornering_turns_dropped_total", "reason=queue_full"), sum("cornering_turns_dropped_total", "reason=queue_stale"))
	fmt.Printf("valhalla requests   ok %.0f, timeout %.0f, error %.0f, no_match %.0f\n",
		sum("cornering_valhalla_requests_total", "result=ok"), sum("cornering_valhalla_requests_total", "result=timeout"),
		sum("cornering_valhalla_requests_total", "result=error"), sum("cornering_valhalla_requests_total", "result=no_match"))
	m.mu.Lock()
	samples := append([]time.Duration(nil), m.samples...)
	m.mu.Unlock()
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	pct := func(p float64) time.Duration {
		if len(samples) == 0 {
			return 0
		}
		return samples[min(len(samples)-1, int(p*float64(len(samples))))].Round(100 * time.Microsecond)
	}
	fmt.Printf("valhalla latency    p50 %v, p95 %v, p99 %v, max %v\n", pct(0.5), pct(0.95), pct(0.99), pct(1))
	fmt.Printf("outcomes            detected %.0f, below_threshold %.0f, no_road_turn %.0f, too_slow %.0f, low_confidence %.0f, unmatched %.0f\n",
		sum("cornering_evaluations_total", "outcome=detected"), sum("cornering_evaluations_total", "outcome=below_threshold"),
		sum("cornering_evaluations_total", "outcome=no_road_turn"), sum("cornering_evaluations_total", "outcome=too_slow"),
		sum("cornering_evaluations_total", "outcome=low_confidence"), sum("cornering_evaluations_total", "outcome=unmatched"))
	fmt.Printf("detections          %d published\n", pub.n.Load())
	fmt.Printf("vehicles in memory  %.0f\n", sum("cornering_vehicles", ""))
}

func cpuTime() time.Duration {
	var ru syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}
