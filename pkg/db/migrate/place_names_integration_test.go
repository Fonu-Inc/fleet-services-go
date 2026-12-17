//go:build integration

package migrate_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/truckmoov/services-go/internal/tracking/application"
	trackinginfra "github.com/truckmoov/services-go/internal/tracking/infrastructure"
	"github.com/truckmoov/services-go/pkg/db/migrate"
	"github.com/truckmoov/services-go/pkg/db/migrations"
)

type stubLocator struct {
	labels func(application.PlaceKey) string
	err    error
}

func (s stubLocator) PlaceLabels(_ context.Context, keys []application.PlaceKey) ([]string, error) {
	if s.err != nil {
		return nil, s.err
	}
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = s.labels(k)
	}
	return out, nil
}

func TestPlaceNamesSweep(t *testing.T) {
	base := envDSN(t, timescaleDSNEnv)
	ctx, cancel := testContext(t)
	defer cancel()

	db := openDB(t, newScratchDatabase(t, base, ""))
	mustExec(ctx, t, db, `CREATE EXTENSION IF NOT EXISTS timescaledb`)
	mustMigrate(ctx, t, db, "tracking", migrations.Tracking(), migrate.LockIDTimescale)
	if got := ledgerVersions(ctx, t, db, "schema_migrations_tracking"); fmt.Sprint(got) != fmt.Sprint([]int64{0, 1, 2, 3, 4, 5, 6}) {
		t.Fatalf("tracking ledger = %v", got)
	}

	repo := trackinginfra.NewPostgresPlaceNameRepository(db)
	keys := make([]application.PlaceKey, 0, 25)
	for i := 0; i < 25; i++ {
		keys = append(keys, application.PlaceKeyOf(6.6+float64(i)/1000, 3.35))
	}

	names, err := repo.PlaceNames(ctx, append(keys, keys[0]))
	if err != nil {
		t.Fatalf("PlaceNames: %v", err)
	}
	if len(names) != 0 {
		t.Fatalf("new keys came back named: %v", names)
	}
	var pending int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM place_names WHERE label IS NULL AND looked_up_at IS NULL`).Scan(&pending); err != nil || pending != 25 {
		t.Fatalf("queued %d (err %v), want 25", pending, err)
	}

	sweep := application.NewPlaceNameSweep(repo, stubLocator{labels: func(k application.PlaceKey) string {
		if k == keys[1] {
			return ""
		}
		return "Acme Road, Lagos"
	}}, slog.Default())
	if n, err := sweep.RunOnce(ctx); err != nil || n != application.PlaceSweepBatch {
		t.Fatalf("first batch claimed %d (err %v), want %d", n, err, application.PlaceSweepBatch)
	}
	if n, err := sweep.RunOnce(ctx); err != nil || n != 25-application.PlaceSweepBatch {
		t.Fatalf("second batch claimed %d (err %v), want the remaining %d", n, err, 25-application.PlaceSweepBatch)
	}
	if n, err := sweep.RunOnce(ctx); err != nil || n != 0 {
		t.Fatalf("looked-up keys were claimed again: %d (err %v)", n, err)
	}

	names, err = repo.PlaceNames(ctx, keys)
	if err != nil {
		t.Fatalf("PlaceNames after sweep: %v", err)
	}
	if len(names) != 24 || names[keys[0]] != "Acme Road, Lagos" {
		t.Fatalf("named %d keys, keys[0] = %q", len(names), names[keys[0]])
	}
	if _, ok := names[keys[1]]; ok {
		t.Fatal("a point with nothing named got a label")
	}

	failing := application.PlaceKeyOf(9.05, 7.49)
	if _, err := repo.PlaceNames(ctx, []application.PlaceKey{failing}); err != nil {
		t.Fatalf("queue failing key: %v", err)
	}
	down := application.NewPlaceNameSweep(repo, stubLocator{err: errors.New("valhalla down")}, slog.Default())
	if n, err := down.RunOnce(ctx); err == nil || n != 1 {
		t.Fatalf("failed lookup: claimed %d, err %v", n, err)
	}
	var attempts int
	var label *string
	var wait time.Duration
	var waitSeconds float64
	if err := db.QueryRowContext(ctx, `
SELECT attempts, label, EXTRACT(EPOCH FROM next_attempt_at - now())
FROM place_names WHERE lat_e4 = $1 AND lng_e4 = $2`, failing.LatE4, failing.LngE4).Scan(&attempts, &label, &waitSeconds); err != nil {
		t.Fatalf("read failed key: %v", err)
	}
	wait = time.Duration(waitSeconds * float64(time.Second))
	if attempts != 1 || label != nil || wait < 50*time.Second || wait > 70*time.Second {
		t.Fatalf("after one failure attempts=%d label=%v retry in %s, want 1, nil, about a minute", attempts, label, wait)
	}
	if n, _ := sweep.RunOnce(ctx); n != 0 {
		t.Fatal("a failed key was retried before its backoff")
	}
	mustExec(ctx, t, db, `UPDATE place_names SET next_attempt_at = now() WHERE lat_e4 = $1 AND lng_e4 = $2`, failing.LatE4, failing.LngE4)
	if n, err := sweep.RunOnce(ctx); err != nil || n != 1 {
		t.Fatalf("retry claimed %d (err %v), want 1", n, err)
	}
	names, err = repo.PlaceNames(ctx, []application.PlaceKey{failing})
	if err != nil || names[failing] != "Acme Road, Lagos" {
		t.Fatalf("retried key = %q (err %v)", names[failing], err)
	}
}
