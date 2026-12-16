package application

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// PlaybackSample is one stored sample, fix or not, with the readings playback shows.
type PlaybackSample struct {
	At         time.Time
	Lat        float64
	Lng        float64
	SpeedKPH   *float64
	Heading    *float64
	EngineOn   *bool
	PowerV     *float64
	ExtPower   *bool
	BatteryPct *float64
	NoFix      bool
	Alarm      string
}

type VehiclePlaybackStore interface {
	// PlaybackSamples returns samples in [from, to), after `after` when set, oldest first; limit <= 0 reads all.
	PlaybackSamples(ctx context.Context, tenantID, vehicleID string, from, to time.Time, after *time.Time, limit int) ([]PlaybackSample, error)
}

type PlaybackPoint struct {
	At         string   `json:"at"`
	Lat        float64  `json:"lat"`
	Lng        float64  `json:"lng"`
	SpeedKPH   *float64 `json:"speed_kph,omitempty"`
	Heading    *float64 `json:"heading,omitempty"`
	EngineOn   *bool    `json:"engine_on,omitempty"`
	ExtPowerV  *float64 `json:"ext_power_v,omitempty"`
	ExtPower   *bool    `json:"external_power,omitempty"`
	BatteryPct *float64 `json:"battery_pct,omitempty"`
	GPSValid   bool     `json:"gps_valid"`
}

type PlaybackEvent struct {
	At     string   `json:"at"`
	Type   string   `json:"type"`
	Lat    *float64 `json:"lat,omitempty"`
	Lng    *float64 `json:"lng,omitempty"`
	Detail string   `json:"detail,omitempty"`
}

type VehiclePlayback struct {
	VehicleID  string          `json:"vehicle_id"`
	From       string          `json:"from"`
	To         string          `json:"to"`
	Points     []PlaybackPoint `json:"points"`
	Events     []PlaybackEvent `json:"events,omitempty"`
	NextCursor string          `json:"next_cursor,omitempty"`
}

const (
	MaxPlaybackRange  = 7 * 24 * time.Hour
	PlaybackPageSize  = 5000
	playbackSignalGap = 10 * time.Minute
	playbackPowerCutV = 1.0
	playbackEventsCap = 2000
	playbackCursorSep = "|"
)

var (
	ErrInvalidPlaybackRange  = errors.New("from must be before to, at most 7 days apart")
	ErrInvalidPlaybackCursor = errors.New("invalid cursor")
)

func (u *VehicleTraceUseCase) WithPlayback(store VehiclePlaybackStore) *VehicleTraceUseCase {
	u.playback = store
	return u
}

// Playback returns every stored sample in the range a page at a time, GPS jumps and
// 0,0 fixes dropped; the first page also carries the events of the whole range.
func (u *VehicleTraceUseCase) Playback(ctx context.Context, tenantID, vehicleID string, from, to time.Time, cursor string) (VehiclePlayback, error) {
	if !from.Before(to) || to.Sub(from) > MaxPlaybackRange {
		return VehiclePlayback{}, ErrInvalidPlaybackRange
	}
	out := VehiclePlayback{VehicleID: vehicleID, From: from.UTC().Format(time.RFC3339), To: to.UTC().Format(time.RFC3339), Points: []PlaybackPoint{}}
	if u.playback == nil || strings.TrimSpace(vehicleID) == "" {
		return out, nil
	}
	var after *time.Time
	var last *PlaybackSample
	if cursor != "" {
		c, err := decodePlaybackCursor(cursor)
		if err != nil {
			return VehiclePlayback{}, err
		}
		after, last = &c.At, c.Kept
	}
	samples, err := u.playback.PlaybackSamples(ctx, tenantID, vehicleID, from, to, after, PlaybackPageSize+1)
	if err != nil {
		return VehiclePlayback{}, err
	}
	more := len(samples) > PlaybackPageSize
	if more {
		samples = trimToWholeInstant(samples[:PlaybackPageSize], samples[PlaybackPageSize].At)
	}
	kept := PlaybackPoints(samples, last)
	for _, s := range kept {
		out.Points = append(out.Points, playbackPoint(s))
	}
	if more && len(samples) > 0 {
		var lastKept *PlaybackSample
		if len(kept) > 0 {
			lastKept = &kept[len(kept)-1]
		} else {
			lastKept = last
		}
		out.NextCursor = encodePlaybackCursor(samples[len(samples)-1].At, lastKept)
	}
	if cursor == "" {
		all := samples
		if more {
			if all, err = u.playback.PlaybackSamples(ctx, tenantID, vehicleID, from, to, nil, 0); err != nil {
				return VehiclePlayback{}, err
			}
		}
		out.Events = PlaybackEvents(all)
	}
	return out, nil
}

// trimToWholeInstant drops trailing samples that share their time with the first sample
// of the next page, so a page never splits one instant and the cursor skips nothing.
func trimToWholeInstant(page []PlaybackSample, next time.Time) []PlaybackSample {
	end := len(page)
	for end > 0 && page[end-1].At.Equal(next) {
		end--
	}
	if end == 0 {
		return page
	}
	return page[:end]
}

func isNullIsland(s PlaybackSample) bool {
	return math.Abs(s.Lat) < 1e-6 && math.Abs(s.Lng) < 1e-6
}

// PlaybackPoints drops 0,0 samples and GPS jumps (the trace's hop rule), measured from
// the last kept fix; `prev` is the last fix kept on the page before.
func PlaybackPoints(samples []PlaybackSample, prev *PlaybackSample) []PlaybackSample {
	kept := make([]PlaybackSample, 0, len(samples))
	var anchor *PlaybackSample
	if prev != nil {
		p := *prev
		anchor = &p
	}
	for _, s := range samples {
		if isNullIsland(s) {
			continue
		}
		if !s.NoFix && anchor != nil {
			gap := s.At.Sub(anchor.At)
			if gap > 0 && gap <= DrivingMaxHop && haversineKM(anchor.Lat, anchor.Lng, s.Lat, s.Lng)/gap.Hours() > DrivingJumpKPH {
				continue
			}
		}
		kept = append(kept, s)
		if !s.NoFix {
			a := s
			anchor = &a
		}
	}
	return kept
}

// PlaybackEvents derives ignition, external power, alarm and signal events from the
// samples of a range, oldest first, each placed at the last good position known then.
func PlaybackEvents(samples []PlaybackSample) []PlaybackEvent {
	events := []PlaybackEvent{}
	var lat, lng *float64
	var engine *bool
	var power *float64
	var supplied *bool
	var lastAlarm string
	add := func(at time.Time, kind, detail string) {
		stamp := at.UTC().Format(time.RFC3339)
		if len(events) >= playbackEventsCap || (len(events) > 0 && events[len(events)-1].Type == kind && events[len(events)-1].At == stamp) {
			return
		}
		e := PlaybackEvent{At: stamp, Type: kind, Detail: detail}
		if lat != nil {
			la, ln := *lat, *lng
			e.Lat, e.Lng = &la, &ln
		}
		events = append(events, e)
	}
	for i, s := range samples {
		silent := i > 0 && s.At.Sub(samples[i-1].At) > playbackSignalGap
		if silent {
			add(samples[i-1].At, "signal_lost", "")
		}
		if !isNullIsland(s) {
			la, ln := s.Lat, s.Lng
			lat, lng = &la, &ln
		}
		if silent {
			add(s.At, "signal_restored", "")
		}
		if s.EngineOn != nil {
			if engine != nil && *engine != *s.EngineOn {
				if *s.EngineOn {
					add(s.At, "ignition_on", "")
				} else {
					add(s.At, "ignition_off", "")
				}
			}
			on := *s.EngineOn
			engine = &on
		}
		if s.PowerV != nil {
			if power != nil && *power >= playbackPowerCutV && *s.PowerV < playbackPowerCutV {
				add(s.At, "power_cut", "")
			} else if power != nil && *power < playbackPowerCutV && *s.PowerV >= playbackPowerCutV {
				add(s.At, "power_restored", "")
			}
			v := *s.PowerV
			power = &v
		}
		if s.ExtPower != nil {
			if supplied != nil && *supplied != *s.ExtPower {
				if *s.ExtPower {
					add(s.At, "power_restored", "")
				} else {
					add(s.At, "power_cut", "")
				}
			}
			on := *s.ExtPower
			supplied = &on
		}
		alarm := strings.TrimSpace(s.Alarm)
		if alarm != "" && alarm != lastAlarm {
			switch alarm {
			case "powerCut":
				add(s.At, "power_cut", alarm)
			case "powerRestored":
				add(s.At, "power_restored", alarm)
			default:
				add(s.At, "alarm", alarm)
			}
		}
		lastAlarm = alarm
	}
	return events
}

func playbackPoint(s PlaybackSample) PlaybackPoint {
	return PlaybackPoint{
		At: s.At.UTC().Format(time.RFC3339Nano), Lat: s.Lat, Lng: s.Lng,
		SpeedKPH: s.SpeedKPH, Heading: s.Heading, EngineOn: s.EngineOn,
		ExtPowerV: s.PowerV, ExtPower: s.ExtPower, BatteryPct: s.BatteryPct, GPSValid: !s.NoFix,
	}
}

type playbackCursor struct {
	At   time.Time
	Kept *PlaybackSample
}

func encodePlaybackCursor(at time.Time, kept *PlaybackSample) string {
	parts := []string{at.UTC().Format(time.RFC3339Nano)}
	if kept != nil {
		parts = append(parts, kept.At.UTC().Format(time.RFC3339Nano),
			strconv.FormatFloat(kept.Lat, 'f', -1, 64), strconv.FormatFloat(kept.Lng, 'f', -1, 64))
	}
	return base64.RawURLEncoding.EncodeToString([]byte(strings.Join(parts, playbackCursorSep)))
}

func decodePlaybackCursor(cursor string) (playbackCursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return playbackCursor{}, ErrInvalidPlaybackCursor
	}
	parts := strings.Split(string(raw), playbackCursorSep)
	at, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil {
		return playbackCursor{}, ErrInvalidPlaybackCursor
	}
	c := playbackCursor{At: at}
	if len(parts) == 4 {
		keptAt, e1 := time.Parse(time.RFC3339Nano, parts[1])
		lat, e2 := strconv.ParseFloat(parts[2], 64)
		lng, e3 := strconv.ParseFloat(parts[3], 64)
		if e1 != nil || e2 != nil || e3 != nil {
			return playbackCursor{}, fmt.Errorf("%w: kept fix", ErrInvalidPlaybackCursor)
		}
		c.Kept = &PlaybackSample{At: keptAt, Lat: lat, Lng: lng}
	} else if len(parts) != 1 {
		return playbackCursor{}, ErrInvalidPlaybackCursor
	}
	return c, nil
}
