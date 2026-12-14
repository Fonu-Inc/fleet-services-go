package dispatchhttp

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/truckmoov/services-go/internal/dispatch/domain"
)

type stopRequest struct {
	Address      string   `json:"address"`
	ContactName  string   `json:"contact_name,omitempty"`
	ContactPhone string   `json:"contact_phone,omitempty"`
	Latitude     *float64 `json:"latitude,omitempty"`
	Longitude    *float64 `json:"longitude,omitempty"`
	Notes        string   `json:"notes,omitempty"`
	CompanyName  string   `json:"company_name,omitempty"`
	Date         string   `json:"date,omitempty"`
	TimeFrom     string   `json:"time_from,omitempty"`
	TimeTo       string   `json:"time_to,omitempty"`
	Kind         string   `json:"kind,omitempty"`
	Group        string   `json:"group,omitempty"`
}

func (s stopRequest) toDomain() domain.JobStop {
	return domain.JobStop{
		Address:      s.Address,
		ContactName:  s.ContactName,
		ContactPhone: s.ContactPhone,
		Latitude:     s.Latitude,
		Longitude:    s.Longitude,
		Notes:        s.Notes,
		CompanyName:  s.CompanyName,
		Date:         s.Date,
		TimeFrom:     s.TimeFrom,
		TimeTo:       s.TimeTo,
		Kind:         s.Kind,
		Group:        s.Group,
	}
}

func (s stopRequest) isEmpty() bool {
	return strings.TrimSpace(s.Address) == "" && s.Latitude == nil && s.Longitude == nil
}

func stopsToDomain(stops []stopRequest) []domain.JobStop {
	converted := make([]domain.JobStop, 0, len(stops))
	for _, s := range stops {
		converted = append(converted, s.toDomain())
	}
	return converted
}

type timeWindowRequest struct {
	PickupStart  *string `json:"pickup_start,omitempty"`
	PickupEnd    *string `json:"pickup_end,omitempty"`
	DropoffStart *string `json:"dropoff_start,omitempty"`
	DropoffEnd   *string `json:"dropoff_end,omitempty"`
}

func (t timeWindowRequest) toDomain() (domain.JobTimeWindow, error) {
	var window domain.JobTimeWindow
	for _, field := range []struct {
		raw    *string
		target **time.Time
	}{
		{t.PickupStart, &window.PickupStart},
		{t.PickupEnd, &window.PickupEnd},
		{t.DropoffStart, &window.DropoffStart},
		{t.DropoffEnd, &window.DropoffEnd},
	} {
		parsed, err := parseTimeValue(field.raw)
		if err != nil {
			return domain.JobTimeWindow{}, err
		}
		*field.target = parsed
	}
	return window, nil
}

type dimensionsRequest struct {
	LengthCm float64 `json:"length_cm,omitempty"`
	WidthCm  float64 `json:"width_cm,omitempty"`
	HeightCm float64 `json:"height_cm,omitempty"`
}

type cargoRequest struct {
	Category        string             `json:"category,omitempty"`
	PackagesCount   int                `json:"packages_count,omitempty"`
	Unit            string             `json:"unit,omitempty"`
	ValueNgn        float64            `json:"value_ngn,omitempty"`
	Dimensions      *dimensionsRequest `json:"dimensions,omitempty"`
	SpecialHandling []string           `json:"special_handling,omitempty"`
	Equipment       []string           `json:"equipment,omitempty"`
}

func (c *cargoRequest) toDomain() domain.JobCargoDetails {
	if c == nil {
		return domain.JobCargoDetails{}
	}
	details := domain.JobCargoDetails{
		Category:        c.Category,
		PackagesCount:   c.PackagesCount,
		Unit:            c.Unit,
		ValueNgn:        c.ValueNgn,
		SpecialHandling: c.SpecialHandling,
		Equipment:       c.Equipment,
	}
	if c.Dimensions != nil {
		details.Dimensions = &domain.JobDimensions{LengthCm: c.Dimensions.LengthCm, WidthCm: c.Dimensions.WidthCm, HeightCm: c.Dimensions.HeightCm}
	}
	return details
}

func (c *cargoRequest) toDomainPtr() *domain.JobCargoDetails {
	if c == nil {
		return nil
	}
	details := c.toDomain()
	return &details
}

// createJobRequest also accepts the flat camelCase fields of the older job form.
type createJobRequest struct {
	JobID                   string            `json:"job_id,omitempty"`
	Reference               string            `json:"reference,omitempty"`
	PickupLocation          string            `json:"pickupLocation,omitempty"`
	PickupAddress           string            `json:"pickupAddress,omitempty"`
	PickupLat               *float64          `json:"pickupLat,omitempty"`
	PickupLng               *float64          `json:"pickupLng,omitempty"`
	DeliveryLocation        string            `json:"deliveryLocation,omitempty"`
	DeliveryAddress         string            `json:"deliveryAddress,omitempty"`
	DeliveryLat             *float64          `json:"deliveryLat,omitempty"`
	DeliveryLng             *float64          `json:"deliveryLng,omitempty"`
	CargoType               string            `json:"cargoType,omitempty"`
	CargoWeight             *float64          `json:"cargoWeight,omitempty"`
	CargoDescription        string            `json:"cargoDescription,omitempty"`
	AdditionalNotes         string            `json:"additionalNotes,omitempty"`
	Notes                   string            `json:"notes,omitempty"`
	Amount                  *float64          `json:"amount,omitempty"`
	Deadline                *string           `json:"deadline,omitempty"`
	Pickup                  stopRequest       `json:"pickup"`
	Dropoff                 stopRequest       `json:"dropoff"`
	Stops                   []stopRequest     `json:"stops,omitempty"`
	RequiredVehicleType     string            `json:"required_vehicle_type,omitempty"`
	LoadWeightKg            *float64          `json:"load_weight_kg,omitempty"`
	LoadVolumeM3            float64           `json:"load_volume_m3,omitempty"`
	EstimatedServiceMinutes int               `json:"estimated_service_minutes,omitempty"`
	Priority                string            `json:"priority,omitempty"`
	TimeWindow              timeWindowRequest `json:"time_window,omitempty"`
	Cargo                   *cargoRequest     `json:"cargo,omitempty"`
}

func (r createJobRequest) pickupStop() stopRequest {
	if !r.Pickup.isEmpty() {
		return r.Pickup
	}
	return stopRequest{Address: firstNonEmptyRaw(r.PickupLocation, r.PickupAddress), Latitude: r.PickupLat, Longitude: r.PickupLng}
}

func (r createJobRequest) dropoffStop() stopRequest {
	if !r.Dropoff.isEmpty() {
		return r.Dropoff
	}
	return stopRequest{Address: firstNonEmptyRaw(r.DeliveryLocation, r.DeliveryAddress), Latitude: r.DeliveryLat, Longitude: r.DeliveryLng}
}

// firstNonEmptyRaw returns the trimmed preferred value, else fallback untouched.
func firstNonEmptyRaw(preferred, fallback string) string {
	if trimmed := strings.TrimSpace(preferred); trimmed != "" {
		return trimmed
	}
	return fallback
}

func (r createJobRequest) stops() []domain.JobStop {
	if len(r.Stops) == 0 {
		return nil
	}
	return stopsToDomain(r.Stops)
}

func (r createJobRequest) initialNote() string {
	return firstNonEmpty(r.Notes, r.AdditionalNotes)
}

func (r createJobRequest) loadWeightKg() float64 {
	if r.LoadWeightKg != nil {
		return *r.LoadWeightKg
	}
	if r.CargoWeight != nil {
		return *r.CargoWeight
	}
	return 0
}

func (r createJobRequest) amountNgn() float64 {
	if r.Amount == nil {
		return 0
	}
	return *r.Amount
}

type updateJobDetailsRequest struct {
	Pickup           *stopRequest   `json:"pickup,omitempty"`
	Dropoff          *stopRequest   `json:"dropoff,omitempty"`
	Stops            *[]stopRequest `json:"stops,omitempty"`
	CargoType        *string        `json:"cargo_type,omitempty"`
	CargoDescription *string        `json:"cargo_description,omitempty"`
	Amount           *float64       `json:"amount,omitempty"`
	Deadline         *string        `json:"deadline,omitempty"`
	LoadWeightKg     *float64       `json:"load_weight_kg,omitempty"`
	LoadVolumeM3     *float64       `json:"load_volume_m3,omitempty"`
	Cargo            *cargoRequest  `json:"cargo,omitempty"`
	VehicleType      *string        `json:"required_vehicle_type,omitempty"`
}

func (r updateJobDetailsRequest) patch() (domain.JobDetailsPatch, error) {
	deadline, err := parseTimeValue(r.Deadline)
	if err != nil {
		return domain.JobDetailsPatch{}, err
	}
	patch := domain.JobDetailsPatch{
		Pickup:           optionalStop(r.Pickup),
		Dropoff:          optionalStop(r.Dropoff),
		CargoType:        r.CargoType,
		CargoDescription: r.CargoDescription,
		AmountNgn:        r.Amount,
		Deadline:         deadline,
		ClearDeadline:    r.Deadline != nil && deadline == nil,
		LoadWeightKg:     r.LoadWeightKg,
		LoadVolumeM3:     r.LoadVolumeM3,
		Cargo:            r.Cargo.toDomainPtr(),
		VehicleType:      r.VehicleType,
	}
	if r.Stops != nil {
		stops := stopsToDomain(*r.Stops)
		patch.Stops = &stops
	}
	return patch, nil
}

func optionalStop(stop *stopRequest) *domain.JobStop {
	if stop == nil {
		return nil
	}
	converted := stop.toDomain()
	return &converted
}

type updateJobSchedulingRequest struct {
	Priority   *string         `json:"priority,omitempty"`
	TimeWindow json.RawMessage `json:"time_window,omitempty"`
}

// timeWindow is nil when absent, empty when sent as null, parsed otherwise.
func (r updateJobSchedulingRequest) timeWindow() (*domain.JobTimeWindow, error) {
	if r.TimeWindow == nil {
		return nil, nil
	}
	if bytes.Equal(bytes.TrimSpace(r.TimeWindow), []byte("null")) {
		return &domain.JobTimeWindow{}, nil
	}
	var raw timeWindowRequest
	decoder := json.NewDecoder(bytes.NewReader(r.TimeWindow))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&raw); err != nil {
		return nil, errors.New("invalid time_window")
	}
	window, err := raw.toDomain()
	if err != nil {
		return nil, err
	}
	return &window, nil
}

type assignJobRequest struct {
	DriverID       string `json:"driver_id"`
	DriverPhone    string `json:"driver_phone,omitempty"`
	DriverPhoneAlt string `json:"driverPhone,omitempty"`
	VehicleID      string `json:"vehicle_id"`
	Reason         string `json:"reason,omitempty"`
}

type cancelJobRequest struct {
	Reason string `json:"reason"`
}

type acknowledgeJobRequest struct {
	DriverID string `json:"driver_id,omitempty"`
}

type updateJobStatusRequest struct {
	Status string `json:"status"`
}

type addPODAttachmentRequest struct {
	Kind       string `json:"kind"`
	URL        string `json:"url"`
	UploadedBy string `json:"uploaded_by,omitempty"`
}

type addJobNoteRequest struct {
	Text     string `json:"text"`
	AuthorID string `json:"author_id,omitempty"`
}

type legacyStatusRequest struct {
	JobID          string `json:"job_id"`
	PreviousStatus string `json:"previous_status,omitempty"`
	NewStatus      string `json:"new_status"`
	VehicleID      string `json:"vehicle_id,omitempty"`
	DriverID       string `json:"driver_id,omitempty"`
	Reason         string `json:"reason,omitempty"`
}
