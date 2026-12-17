package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/truckmoov/services-go/internal/tracking/application"
	"github.com/truckmoov/services-go/internal/tracking/infrastructure"
	trackinghttp "github.com/truckmoov/services-go/internal/tracking/interfaces/http"
	httpx "github.com/truckmoov/services-go/pkg/http"
	"github.com/truckmoov/services-go/pkg/identity"
)

type fixedClock struct{ now time.Time }

func (c fixedClock) Now() time.Time { return c.now }

type noTrackStore struct{}

func (noTrackStore) VehicleTrack(context.Context, string, string, time.Time, time.Time, int) ([]application.TrackPoint, error) {
	return nil, nil
}

type countingQuarantineStore struct {
	application.QuarantineStore
	blockedCalls atomic.Int32
}

func (s *countingQuarantineStore) BlockedIMEIs(ctx context.Context) ([]string, error) {
	s.blockedCalls.Add(1)
	return s.QuarantineStore.BlockedIMEIs(ctx)
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) count(event string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Count(b.buf.String(), "msg="+event)
}

func bearer(secret, tenantID string) string {
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"user-1","email":"tracking@example.com","role":"DISPATCHER","tenantId":"` + tenantID + `","exp":` + fmt.Sprint(time.Now().Add(time.Hour).Unix()) + `}`))
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(payload))
	return payload + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func TestTimescaleRetryWiresStoresAfterFailures(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	clock := fixedClock{now: time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)}
	logs := &lockedBuffer{}
	log := slog.New(slog.NewTextHandler(logs, nil))

	telemetry := infrastructure.NewInMemoryTelemetryRepository()
	quarantineStore := &countingQuarantineStore{QuarantineStore: infrastructure.NewInMemoryQuarantineRepository()}
	const failures = 3
	var calls atomic.Int32
	var closed atomic.Bool
	ts := &timescale{
		connect: func(context.Context) (telemetryStores, error) {
			if calls.Add(1) <= failures {
				return telemetryStores{close: func() {}}, stageError{"ping", errors.New("too many clients already")}
			}
			return telemetryStores{
				telemetry:  telemetry,
				tripStats:  application.NewTripStatsUseCase(noTrackStore{}, clock),
				quarantine: quarantineStore,
				close:      func() { closed.Store(true) },
			}, nil
		},
		log:     log,
		minWait: time.Millisecond,
		maxWait: 4 * time.Millisecond,
	}
	ts.start(ctx)
	if ts.err == nil {
		t.Fatal("first attempt should fail")
	}

	latest := infrastructure.NewInMemoryLatestLocationRepository()
	history := infrastructure.NewInMemoryLocationHistoryRepository()
	ingest := application.NewIngestLocationUseCase(nil, latest, clock, nil, "default", history, application.TelemetryConfig{}, infrastructure.NewInMemoryIMEIResolver(), nil)
	query := application.NewTrackingQueryUseCase(latest, history, "default")
	quarantine := application.NewQuarantine(infrastructure.NewInMemoryQuarantineRepository(), clock)
	handler := trackinghttp.NewHandler(ingest, nil, query, nil, "", nil, nil)
	mux := http.NewServeMux()
	handler.RegisterRoutes(httpx.NewRoutes(mux, false, nil, nil))
	server := httpx.WithAuthContext(mux, identity.SharedSecretVerifier("replace-me"))
	get := func(path string) int {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+bearer("replace-me", "tenant-1"))
		res := httptest.NewRecorder()
		server.ServeHTTP(res, req)
		return res.Code
	}
	const daily = "/tracking/insights/daily?vehicle_ids=v1&days=1&tz=Africa/Lagos"
	if code := get(daily); code != http.StatusServiceUnavailable {
		t.Fatalf("before wiring: status %d, want 503", code)
	}

	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				get(daily)
			}
		}
	}()

	var hooked atomic.Bool
	ts.onReady(func(ready telemetryStores) { hooked.Store(ready.telemetry != nil) })
	ts.whenReady(ctx, telemetryConsumers{
		ingest:     ingest,
		quarantine: quarantine,
		query:      query,
		handler:    handler,
		deviceQuery: func(store application.TelemetryStore) *application.DeviceTelemetryQueryUseCase {
			return application.NewDeviceTelemetryQueryUseCase(store, clock, 600, nil)
		},
	}.wire(ctx))

	deadline := time.Now().Add(5 * time.Second)
	for get(daily) != http.StatusOK {
		if time.Now().After(deadline) {
			t.Fatalf("telemetry never wired after %d attempts, status %d", calls.Load(), get(daily))
		}
		time.Sleep(time.Millisecond)
	}
	close(stop)
	wg.Wait()

	if got := calls.Load(); got != failures+1 {
		t.Fatalf("connect attempts = %d, want %d", got, failures+1)
	}
	if code := get("/tracking/devices/device-1/overview"); code == http.StatusServiceUnavailable {
		t.Fatal("device telemetry still answers 503 after wiring")
	}
	if quarantineStore.blockedCalls.Load() == 0 {
		t.Fatal("quarantine did not switch to the recovered store")
	}
	deadline = time.Now().Add(5 * time.Second)
	for logs.count("timescale_recovered") == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if n := logs.count("timescale_unavailable"); n != 1 {
		t.Fatalf("timescale_unavailable logged %d times, want once", n)
	}
	if n := logs.count("timescale_recovered"); n != 1 {
		t.Fatalf("timescale_recovered logged %d times, want once", n)
	}
	if !hooked.Load() {
		t.Fatal("onReady hook did not run with the recovered stores")
	}
	ts.close()
	if !closed.Load() {
		t.Fatal("close did not reach the database opened by the retry")
	}
}

func TestTimescaleRetryStopsWithContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var calls atomic.Int32
	ts := &timescale{
		connect: func(context.Context) (telemetryStores, error) {
			calls.Add(1)
			return telemetryStores{close: func() {}}, stageError{"ping", errors.New("refused")}
		},
		log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		minWait: time.Hour,
		maxWait: time.Hour,
	}
	ts.start(ctx)
	done := make(chan struct{})
	go func() {
		ts.retry(ctx, func(telemetryStores) { t.Error("wired without a working store") })
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("retry did not stop when the context ended")
	}
	if calls.Load() != 1 {
		t.Fatalf("connect attempts = %d, want 1", calls.Load())
	}
}
