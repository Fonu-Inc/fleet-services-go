package trackinghttp

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/truckmoov/services-go/internal/tracking/application"
)

var errIMEIRequired = errors.New("imei is required")

type vendorAdapter interface {
	decode(r *http.Request) (application.IngestLocationCommand, error)
}

type ingestRequest struct {
	IMEI      string   `json:"imei"`
	TenantID  string   `json:"tenant_id"`
	VehicleID string   `json:"vehicle_id"`
	DeviceID  string   `json:"device_id"`
	Latitude  float64  `json:"lat"`
	Longitude float64  `json:"lng"`
	SpeedKPH  *float64 `json:"speed_kph,omitempty"`
	Heading   *float64 `json:"heading,omitempty"`
	AccuracyM *float64 `json:"accuracy_m,omitempty"`
	FixTime   string   `json:"fix_time,omitempty"`
}

// genericAdapter derives identity from the IMEI only; body tenant/vehicle/device ids are never trusted.
type genericAdapter struct{}

func (genericAdapter) decode(r *http.Request) (application.IngestLocationCommand, error) {
	var req ingestRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return application.IngestLocationCommand{}, fmt.Errorf("invalid body: %w", err)
	}
	imei := strings.TrimSpace(req.IMEI)
	if imei == "" {
		return application.IngestLocationCommand{}, errIMEIRequired
	}
	if req.TenantID != "" || req.VehicleID != "" || req.DeviceID != "" {
		slog.Debug("ingest_body_identity_ignored", "imei", imei, "tenant", req.TenantID, "vehicle", req.VehicleID, "device", req.DeviceID)
	}
	return application.IngestLocationCommand{
		IMEI:      imei,
		Latitude:  req.Latitude,
		Longitude: req.Longitude,
		SpeedKPH:  req.SpeedKPH,
		Heading:   req.Heading,
		AccuracyM: req.AccuracyM,
		FixTime:   req.FixTime,
		Protocol:  "generic",
	}, nil
}

type teltonikaPayload struct {
	IMEI      string  `json:"imei"`
	Timestamp int64   `json:"timestamp"`
	Lat       float64 `json:"lat"`
	Lng       float64 `json:"lng"`
	Speed     float64 `json:"speed"`
	Angle     float64 `json:"angle"`
	Altitude  float64 `json:"altitude"`
	TenantID  string  `json:"tenant_id"`
}

type teltonikaAdapter struct{}

func (teltonikaAdapter) decode(r *http.Request) (application.IngestLocationCommand, error) {
	var p teltonikaPayload
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		return application.IngestLocationCommand{}, fmt.Errorf("invalid teltonika payload: %w", err)
	}
	speed := p.Speed
	heading := p.Angle
	var fixTime string
	if p.Timestamp > 0 {
		fixTime = time.Unix(p.Timestamp, 0).UTC().Format(time.RFC3339)
	}
	return application.IngestLocationCommand{
		IMEI:      p.IMEI,
		Latitude:  p.Lat,
		Longitude: p.Lng,
		SpeedKPH:  &speed,
		Heading:   &heading,
		FixTime:   fixTime,
		Protocol:  "teltonika",
	}, nil
}

type queclinkPayload struct {
	UniqueID string  `json:"unique_id"`
	Lat      float64 `json:"latitude"`
	Lng      float64 `json:"longitude"`
	SpeedKMH float64 `json:"speed_kmh"`
	Course   float64 `json:"course"`
	Accuracy float64 `json:"accuracy_m"`
	FixTime  string  `json:"fix_time"`
	TenantID string  `json:"tenant_id"`
}

type queclinkAdapter struct{}

func (queclinkAdapter) decode(r *http.Request) (application.IngestLocationCommand, error) {
	var p queclinkPayload
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		return application.IngestLocationCommand{}, fmt.Errorf("invalid queclink payload: %w", err)
	}
	speed := p.SpeedKMH
	heading := p.Course
	accuracy := p.Accuracy
	return application.IngestLocationCommand{
		IMEI:      p.UniqueID,
		Latitude:  p.Lat,
		Longitude: p.Lng,
		SpeedKPH:  &speed,
		Heading:   &heading,
		AccuracyM: &accuracy,
		FixTime:   p.FixTime,
		Protocol:  "queclink",
	}, nil
}

// traccarPayload is Traccar position forwarding (forward.json=true); device.uniqueId is the IMEI.
type traccarPayload struct {
	Position struct {
		ID         int64          `json:"id"`
		Protocol   string         `json:"protocol"`
		Latitude   float64        `json:"latitude"`
		Longitude  float64        `json:"longitude"`
		Speed      float64        `json:"speed"`
		Course     float64        `json:"course"`
		Valid      *bool          `json:"valid"`
		DeviceTime string         `json:"deviceTime"`
		ServerTime string         `json:"serverTime"`
		Outdated   bool           `json:"outdated"`
		FixTime    string         `json:"fixTime"`
		Attributes map[string]any `json:"attributes"`
	} `json:"position"`
	Device struct {
		UniqueID string `json:"uniqueId"`
	} `json:"device"`
}

type traccarAdapter struct{}

const knotsToKPH = 1.852

func (traccarAdapter) decode(r *http.Request) (application.IngestLocationCommand, error) {
	var p traccarPayload
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		return application.IngestLocationCommand{}, fmt.Errorf("invalid traccar payload: %w", err)
	}
	speed := p.Position.Speed * knotsToKPH
	heading := p.Position.Course
	fixTime := p.Position.FixTime
	if fixTime == "" {
		fixTime = p.Position.DeviceTime
	}
	attrs := p.Position.Attributes
	var vendorPositionID string
	if p.Position.ID != 0 {
		vendorPositionID = strconv.FormatInt(p.Position.ID, 10)
	}
	return application.IngestLocationCommand{
		IMEI:             p.Device.UniqueID,
		Latitude:         p.Position.Latitude,
		Longitude:        p.Position.Longitude,
		SpeedKPH:         &speed,
		Heading:          &heading,
		BatteryLevel:     application.BatteryPercent(attrFloat(attrs, "batteryLevel")), // "battery" is volts (GT06), not percent
		SignalStrength:   application.SignalPercent(p.Position.Protocol, attrFloat(attrs, "rssi", "signal")),
		FuelLevel:        attrFloat(attrs, "fuel", "fuelLevel"),
		EngineOn:         attrBool(attrs, "ignition"),
		ExternalPower:    attrBool(attrs, "charge"),
		FirmwareVersion:  attrString(attrs, "firmware", "version"),
		BatteryVoltage:   attrFloat(attrs, "battery"),
		PowerVoltage:     attrFloat(attrs, "power"),
		OdometerM:        attrFloat(attrs, "odometer"),
		DistanceM:        attrFloat(attrs, "totalDistance"),
		Satellites:       attrFloat(attrs, "sat"),
		ICCID:            attrString(attrs, "iccid"),
		Alarm:            attrString(attrs, "alarm"),
		NoFix:            p.Position.Outdated || (p.Position.Valid != nil && !*p.Position.Valid),
		VendorReceivedAt: p.Position.ServerTime,
		FixTime:          fixTime,
		Protocol:         p.Position.Protocol,
		VendorPositionID: vendorPositionID,
	}, nil
}

func attrFloat(m map[string]any, keys ...string) *float64 {
	for _, k := range keys {
		switch n := m[k].(type) {
		case float64:
			return &n
		case int:
			f := float64(n)
			return &f
		}
	}
	return nil
}

func attrBool(m map[string]any, keys ...string) *bool {
	for _, k := range keys {
		if b, ok := m[k].(bool); ok {
			return &b
		}
	}
	return nil
}

func attrString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func resolveAdapter(vendor string) (vendorAdapter, bool) {
	switch vendor {
	case "generic", "":
		return genericAdapter{}, true
	case "teltonika":
		return teltonikaAdapter{}, true
	case "traccar":
		return traccarAdapter{}, true
	case "queclink":
		return queclinkAdapter{}, true
	default:
		return nil, false
	}
}
