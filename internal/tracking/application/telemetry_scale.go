package application

import (
	"math"
	"strings"
)

// signalBars is the top of the GSM signal-bar scale a protocol reports in
// Traccar's rssi attribute. Protocols not listed are read as 3GPP CSQ (0-31).
var signalBars = map[string]float64{
	"gt06":      4,
	"teltonika": 5,
}

const csqUnknown = 99

// SignalPercent scales a tracker's raw signal reading to 0-100. Negative
// readings are dBm (-113 worst, -51 best); positive ones are bars or CSQ
// depending on the protocol. Nil when the reading is absent or unknowable.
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

// BatteryPercent keeps a battery level that is already a percentage (Traccar's
// batteryLevel) inside 0-100. Battery voltage is not converted: the curve
// depends on the cell, which the platform does not know.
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

// FuelPercent passes a reading through only when it can be a tank percentage;
// trackers that report litres send values this cannot tell apart, see TD-25.
func FuelPercent(raw *float64) *float64 {
	if raw == nil || math.IsNaN(*raw) || *raw < 0 || *raw > 100 {
		return nil
	}
	v := *raw
	return &v
}
