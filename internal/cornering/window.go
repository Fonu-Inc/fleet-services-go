package cornering

import (
	"sort"
	"time"
)

type Fix struct {
	EventID    string
	TenantID   string
	VehicleID  string
	DeviceID   string
	Time       time.Time
	Lat        float64
	Lon        float64
	SpeedKPH   float64
	HasSpeed   bool
	Heading    float64
	HasHeading bool
	// ReceivedAt is when the worker took the fix, for end-to-end latency.
	ReceivedAt time.Time
}

func (f Fix) point() point { return point{Lat: f.Lat, Lon: f.Lon} }

type TriggerConfig struct {
	WindowSize    int
	MinTurnDeg    float64
	MinSpeedKPH   float64
	MaxExtensions int
	// A longer silence starts a new window: the old fixes no longer describe the same stretch of road.
	MaxGap time.Duration
}

// TurnRequest is one candidate turn: the window around it, with Trigger the first fix after the course change.
type TurnRequest struct {
	Fixes    []Fix
	Trigger  int
	QueuedAt time.Time
}

type pendingTurn struct {
	trigger    time.Time
	extensions int
}

// window holds one vehicle's recent fixes in fix-time order.
type window struct {
	fixes    []Fix
	pending  *pendingTurn
	lastSeen time.Time
}

// add returns a turn to evaluate once the fix after a turn arrives. A turn that keeps going
// (a roundabout, a long bend) extends the wait so it is sent as one request, not several.
func (w *window) add(f Fix, cfg TriggerConfig) *TurnRequest {
	n := len(w.fixes)
	if n > 0 {
		last := w.fixes[n-1]
		if !f.Time.After(last.Time) {
			w.insertLate(f, cfg)
			return nil
		}
		if f.Time.Sub(last.Time) > cfg.MaxGap {
			w.fixes = w.fixes[:0]
			w.pending = nil
			n = 0
		}
	}
	if !f.HasSpeed && n > 0 {
		last := w.fixes[n-1]
		if dt := f.Time.Sub(last.Time).Seconds(); dt > 0 {
			f.SpeedKPH = distanceM(last.point(), f.point()) / dt * 3.6
			f.HasSpeed = true
		}
	}
	w.fixes = append(w.fixes, f)
	if len(w.fixes) > cfg.WindowSize {
		w.fixes = append(w.fixes[:0], w.fixes[len(w.fixes)-cfg.WindowSize:]...)
	}
	last := len(w.fixes) - 1
	turning := courseChangeAt(w.fixes, last, cfg) >= cfg.MinTurnDeg

	if w.pending != nil {
		if turning && w.pending.extensions < cfg.MaxExtensions {
			w.pending.extensions++
			return nil
		}
		req := w.request(w.pending.trigger)
		w.pending = nil
		return req
	}
	if turning {
		w.pending = &pendingTurn{trigger: f.Time}
	}
	return nil
}

func (w *window) request(trigger time.Time) *TurnRequest {
	idx := -1
	for i, f := range w.fixes {
		if f.Time.Equal(trigger) {
			idx = i
			break
		}
	}
	if idx < 1 {
		return nil
	}
	fixes := make([]Fix, len(w.fixes))
	copy(fixes, w.fixes)
	return &TurnRequest{Fixes: fixes, Trigger: idx}
}

// insertLate keeps a buffered upload in order without letting it trigger anything.
func (w *window) insertLate(f Fix, cfg TriggerConfig) {
	i := sort.Search(len(w.fixes), func(i int) bool { return !w.fixes[i].Time.Before(f.Time) })
	if i < len(w.fixes) && w.fixes[i].Time.Equal(f.Time) {
		return
	}
	if i == 0 && len(w.fixes) >= cfg.WindowSize {
		return
	}
	w.fixes = append(w.fixes, Fix{})
	copy(w.fixes[i+1:], w.fixes[i:])
	w.fixes[i] = f
	if len(w.fixes) > cfg.WindowSize {
		w.fixes = append(w.fixes[:0], w.fixes[len(w.fixes)-cfg.WindowSize:]...)
	}
}

const minMoveForBearingM = 5

// courseChangeAt is the change of course arriving at fix i, or 0 when it cannot be told or the
// vehicle is too slow for its heading to mean anything.
func courseChangeAt(fixes []Fix, i int, cfg TriggerConfig) float64 {
	if i < 1 {
		return 0
	}
	prev, cur := fixes[i-1], fixes[i]
	if !prev.HasSpeed || !cur.HasSpeed || (prev.SpeedKPH+cur.SpeedKPH)/2 < cfg.MinSpeedKPH {
		return 0
	}
	if prev.HasHeading && cur.HasHeading {
		return absTurnDeg(prev.Heading, cur.Heading)
	}
	if i < 2 {
		return 0
	}
	before := fixes[i-2]
	if distanceM(before.point(), prev.point()) < minMoveForBearingM || distanceM(prev.point(), cur.point()) < minMoveForBearingM {
		return 0
	}
	return absTurnDeg(bearingDeg(before.point(), prev.point()), bearingDeg(prev.point(), cur.point()))
}
