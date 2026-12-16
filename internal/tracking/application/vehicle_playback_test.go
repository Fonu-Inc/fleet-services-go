package application

import (
	"testing"
	"time"
)

func TestPlaybackEventsAndPoints(t *testing.T) {
	t0 := time.Date(2026, 12, 16, 22, 0, 0, 0, time.UTC)
	on, off := true, false
	v12, v0 := 12.4, 0.2
	samples := []PlaybackSample{
		{At: t0, Lat: 0, Lng: 0, NoFix: true, EngineOn: &off},
		{At: t0.Add(time.Minute), Lat: 6.6, Lng: 3.35, EngineOn: &off, PowerV: &v12},
		{At: t0.Add(2 * time.Minute), Lat: 6.6, Lng: 3.35, NoFix: true},
		{At: t0.Add(3 * time.Minute), Lat: 6.6, Lng: 3.35, EngineOn: &on, PowerV: &v12},
		{At: t0.Add(4 * time.Minute), Lat: 9.9, Lng: 7.0, EngineOn: &on},
		{At: t0.Add(5 * time.Minute), Lat: 6.601, Lng: 3.35, PowerV: &v0, Alarm: "powerCut"},
		{At: t0.Add(6 * time.Minute), Lat: 6.601, Lng: 3.35, Alarm: "powerCut"},
		{At: t0.Add(30 * time.Minute), Lat: 6.602, Lng: 3.35, EngineOn: &off, Alarm: "sos"},
	}

	got := []string{}
	for _, e := range PlaybackEvents(samples) {
		got = append(got, e.Type+"@"+e.At)
	}
	want := []string{
		"ignition_on@2026-12-16T22:03:00Z",
		"power_cut@2026-12-16T22:05:00Z",
		"signal_lost@2026-12-16T22:06:00Z",
		"signal_restored@2026-12-16T22:30:00Z",
		"ignition_off@2026-12-16T22:30:00Z",
		"alarm@2026-12-16T22:30:00Z",
	}
	if len(got) != len(want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("events = %v, want %v", got, want)
		}
	}

	points := PlaybackPoints(samples, nil)
	if len(points) != 6 {
		t.Fatalf("points = %d, want 6 (0,0 and the jump to 9.9,7.0 dropped)", len(points))
	}
	for _, p := range points {
		if p.Lat == 0 || p.Lat == 9.9 {
			t.Fatalf("kept %v", p)
		}
	}
}

func TestPlaybackCursorRoundTrip(t *testing.T) {
	at := time.Date(2026, 12, 16, 22, 0, 0, 123000000, time.UTC)
	kept := PlaybackSample{At: at.Add(-time.Second), Lat: 6.60783, Lng: 3.35469}
	c, err := decodePlaybackCursor(encodePlaybackCursor(at, &kept))
	if err != nil || !c.At.Equal(at) || c.Kept == nil || c.Kept.Lat != kept.Lat || !c.Kept.At.Equal(kept.At) {
		t.Fatalf("round trip = %+v, %v", c, err)
	}
	if _, err := decodePlaybackCursor("not-base64!"); err == nil {
		t.Fatal("bad cursor accepted")
	}
}

func TestPlaybackEventsFromExternalPower(t *testing.T) {
	t0 := time.Date(2026, 12, 16, 22, 0, 0, 0, time.UTC)
	on, off := true, false
	samples := []PlaybackSample{
		{At: t0, Lat: 6.6, Lng: 3.35},
		{At: t0.Add(time.Minute), Lat: 6.6, Lng: 3.35, ExtPower: &on},
		{At: t0.Add(2 * time.Minute), Lat: 6.6, Lng: 3.35, ExtPower: &off, Alarm: "powerCut"},
		{At: t0.Add(3 * time.Minute), Lat: 6.6, Lng: 3.35},
		{At: t0.Add(4 * time.Minute), Lat: 6.6, Lng: 3.35, ExtPower: &on},
	}
	got := []string{}
	for _, e := range PlaybackEvents(samples) {
		got = append(got, e.Type+"@"+e.At)
	}
	want := []string{"power_cut@2026-12-16T22:02:00Z", "power_restored@2026-12-16T22:04:00Z"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("events = %v, want %v", got, want)
	}
}
