package infrastructure

import (
	"context"
	"database/sql"
	"log/slog"
	"math"
	"os"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/truckmoov/services-go/internal/tracking/application"
)

func TestDailyDriving_CountsTimeInsideTripsLikeFindTrips(t *testing.T) {
	dsn := os.Getenv("TRACKING_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("TRACKING_TEST_PG_DSN not set")
	}
	ctx := context.Background()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec("DROP TABLE IF EXISTS telemetry_samples CASCADE"); err != nil {
		t.Fatalf("drop: %v", err)
	}
	repo := NewTimescaleTelemetryRepository(db, slog.New(slog.DiscardHandler), 0)
	if err := repo.EnsureSchema(ctx); err != nil {
		t.Fatalf("ensure schema: %v", err)
	}

	lagos, _ := time.LoadLocation("Africa/Lagos")
	day := time.Date(2026, 12, 18, 0, 0, 0, 0, lagos)
	lat, lng := 6.45, 3.40
	var points []application.TracePoint
	at := day.Add(8 * time.Hour)
	add := func(minutes int, kph float64) {
		for range minutes {
			at = at.Add(time.Minute)
			lat += kph / 60 / 111
			speed := kph
			points = append(points, application.TracePoint{At: at, Lat: lat, Lng: lng, SpeedKPH: &speed})
		}
	}
	points = append(points, application.TracePoint{At: at, Lat: lat, Lng: lng, SpeedKPH: new(float64)})
	add(10, 40) // driving
	add(4, 2)   // crawling in traffic, engine_on never reported
	add(10, 40)
	add(3, 0) // comes to rest
	at = at.Add(40 * time.Minute)
	add(1, 0)
	add(15, 30) // a second trip after a long stop
	add(2, 0)

	parkedFrom := len(points)
	at = at.Add(30 * time.Minute)
	add(5, 0) // parked with the engine running, long after the last trip
	for i, p := range points {
		var engine *bool
		if i >= parkedFrom {
			engine = new(true)
		}
		if _, err := db.Exec(`INSERT INTO telemetry_samples (tenant_id, device_id, vehicle_id, observed_at, latitude, longitude, speed_kph, engine_on)
			VALUES ('t1', 'd1', 'v1', $1, $2, $3, $4, $5)`, p.At, p.Lat, p.Lng, *p.SpeedKPH, engine); err != nil {
			t.Fatalf("insert: %v", err)
		}
	}

	trips := application.FindTrips("v1", points, day.Add(48*time.Hour))
	var tripMinutes float64
	for _, trip := range trips {
		tripMinutes += trip.DurationMinutes
	}

	days, err := repo.DailyDriving(ctx, "t1", []string{"v1"}, day, day.Add(24*time.Hour), "Africa/Lagos")
	if err != nil {
		t.Fatalf("daily driving: %v", err)
	}
	if len(days) != 1 {
		t.Fatalf("want one day, got %+v", days)
	}
	got := days[0]
	if len(trips) != 2 || got.Trips != len(trips) {
		t.Fatalf("trips: FindTrips %d, DailyDriving %d", len(trips), got.Trips)
	}
	if math.Abs(got.DrivingMinutes-tripMinutes) > 0.5 {
		t.Fatalf("driving minutes: DailyDriving %.1f, FindTrips %.1f", got.DrivingMinutes, tripMinutes)
	}
	if got.IdleMinutes != 4 {
		t.Fatalf("idle: want the 4 parked hops after the first engine-on fix, got %.1f", got.IdleMinutes)
	}
	if got.DrivingMinutes < 40 {
		t.Fatalf("the 4 minutes of crawling should count as driving, got %.1f", got.DrivingMinutes)
	}
}
