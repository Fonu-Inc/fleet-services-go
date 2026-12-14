package application

import (
	"math"
	"strings"
)

// signalBars is the top of a protocol's rssi bar scale; unlisted protocols report 3GPP CSQ (0-31).
var signalBars = map[string]float64{
	"gt06":      4,
	"teltonika": 5,
}

const csqUnknown = 99

// SignalPercent reads negatives as dBm (-113 worst, -51 best) and positives as bars or CSQ.
func SignalPercent(protocol string, raw *float64) *float64 {
	if raw == nil {
		return nil
	}
	v := *raw
	var pct float64
	switch top, ok := signalBars[strings.ToLower(strings.TrimSpace(protocol))]; {
	case v < 0:
		pct = (v + 113) / 62 * 100
	case ok:
		pct = v / top * 100
	case v == csqUnknown || v > 31:
		return nil
	default:
		pct = v / 31 * 100
	}
	return clampPercent(pct)
}

// BatteryPercent does not convert voltage: the curve depends on a cell the platform does not know.
func BatteryPercent(raw *float64) *float64 {
	if raw == nil {
		return nil
	}
	return clampPercent(*raw)
}

func clampPercent(v float64) *float64 {
	if v < 0 {
		v = 0
	}
	if v > 100 {
		v = 100
	}
	v = float64(int(v + 0.5))
	return &v
}

// FuelPercent cannot tell litres from percent within 0-100, see TD-25.
func FuelPercent(raw *float64) *float64 {
	if raw == nil || math.IsNaN(*raw) || *raw < 0 || *raw > 100 {
		return nil
	}
	v := *raw
	return &v
}
