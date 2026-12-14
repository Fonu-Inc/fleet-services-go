package domain

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

type JobPriority string

const (
	PriorityLow    JobPriority = "low"
	PriorityNormal JobPriority = "normal"
	PriorityHigh   JobPriority = "high"
	PriorityUrgent JobPriority = "urgent"
)

type JobStop struct {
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
	// Kind and Group describe an in-between stop: "pickup" or "delivery" (empty for a plain
	// drop-by), and the id that pairs a pickup with its delivery, which must come after it.
	Kind  string `json:"kind,omitempty"`
	Group string `json:"group,omitempty"`
}

const (
	StopKindPickup   = "pickup"
	StopKindDelivery = "delivery"
)

type JobDimensions struct {
	LengthCm float64 `json:"length_cm,omitempty"`
	WidthCm  float64 `json:"width_cm,omitempty"`
	HeightCm float64 `json:"height_cm,omitempty"`
}

// JobCargoDetails is what the job wizard collects beyond the core cargo
// fields. Stored in the job payload, so it needs no column of its own.
type JobCargoDetails struct {
	Category        string         `json:"cargo_category,omitempty"`
	PackagesCount   int            `json:"packages_count,omitempty"`
	Unit            string         `json:"cargo_unit,omitempty"`
	ValueNgn        float64        `json:"cargo_value_ngn,omitempty"`
	Dimensions      *JobDimensions `json:"dimensions,omitempty"`
	SpecialHandling []string       `json:"special_handling,omitempty"`
	Equipment       []string       `json:"equipment,omitempty"`
}

type JobAttachment struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	ContentType string    `json:"content_type,omitempty"`
	SizeBytes   int64     `json:"size_bytes"`
	UploadedAt  time.Time `json:"uploaded_at"`
}

// JobPunctuality records how a delivered job met its deadline. Stored at
// completion rather than recomputed later: the traffic that made a driver late
// is not observable after the fact.
type JobPunctuality struct {
	Deadline                time.Time `json:"deadline"`
	CompletedAt             time.Time `json:"completed_at"`
	TrafficAllowanceSeconds int64     `json:"traffic_allowance_seconds"`
	LatenessSeconds         int64     `json:"lateness_seconds"`
	OnTime                  bool      `json:"on_time"`
}

type JobTimeWindow struct {
	PickupStart  *time.Time `json:"pickup_start,omitempty"`
	PickupEnd    *time.Time `json:"pickup_end,omitempty"`
	DropoffStart *time.Time `json:"dropoff_start,omitempty"`
	DropoffEnd   *time.Time `json:"dropoff_end,omitempty"`
}

type JobNote struct {
	ID        string    `json:"id"`
	Text      string    `json:"text"`
	AuthorID  string    `json:"author_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type JobPODAttachment struct {
	ID         string    `json:"id"`
	Kind       string    `json:"kind"`
	URL        string    `json:"url"`
	UploadedBy string    `json:"uploaded_by,omitempty"`
	UploadedAt time.Time `json:"uploaded_at"`
}

type JobTimelineEntry struct {
	ID         string            `json:"id"`
	Type       string            `json:"type"`
	Summary    string            `json:"summary"`
	OccurredAt time.Time         `json:"occurred_at"`
	Metadata   map[string]string `json:"metadata,omitempty"`
}

type Job struct {
	ID               string    `json:"id"`
	Reference        string    `json:"reference,omitempty"`
	TenantID         string    `json:"tenant_id"`
	Pickup           JobStop   `json:"pickup"`
	Dropoff          JobStop   `json:"dropoff"`
	Stops            []JobStop `json:"stops,omitempty"`
	CargoType        string    `json:"cargo_type,omitempty"`
	CargoDescription string    `json:"cargo_description,omitempty"`
	JobCargoDetails
	Attachments             []JobAttachment       `json:"attachments"`
	AmountNgn               float64               `json:"amount_ngn,omitempty"`
	Deadline                *time.Time            `json:"deadline,omitempty"`
	RequiredVehicleType     string                `json:"required_vehicle_type,omitempty"`
	LoadWeightKg            float64               `json:"load_weight_kg,omitempty"`
	LoadVolumeM3            float64               `json:"load_volume_m3,omitempty"`
	EstimatedServiceMinutes int                   `json:"estimated_service_minutes,omitempty"`
	Priority                JobPriority           `json:"priority"`
	TimeWindow              JobTimeWindow         `json:"time_window"`
	Status                  JobStatus             `json:"status"`
	AssignedDriverID        string                `json:"assigned_driver_id,omitempty"`
	AssignedDriverPhone     string                `json:"assigned_driver_phone,omitempty"`
	AssignedVehicleID       string                `json:"assigned_vehicle_id,omitempty"`
	CancellationReason      string                `json:"cancellation_reason,omitempty"`
	AcknowledgedAt          *time.Time            `json:"acknowledged_at,omitempty"`
	DeliveredAt             *time.Time            `json:"delivered_at,omitempty"`
	Notes                   []JobNote             `json:"notes"`
	PODAttachments          []JobPODAttachment    `json:"pod_attachments"`
	DriverStatusRequests    []DriverStatusRequest `json:"driver_status_requests"`
	Timeline                []JobTimelineEntry    `json:"timeline"`
	Punctuality             *JobPunctuality       `json:"punctuality,omitempty"`
	CreatedBy               *string               `json:"created_by"`
	CreatedAt               time.Time             `json:"created_at"`
	UpdatedAt               time.Time             `json:"updated_at"`
	// Version is the stored copy this job was read from. Save refuses a job
	// whose version is no longer the stored one, then stores Version+1.
	Version int64 `json:"version,omitempty"`
}

func NewJob(params Job) (Job, error) {
	if strings.TrimSpace(params.ID) == "" {
		return Job{}, errors.New("job id is required")
	}
	if strings.TrimSpace(params.TenantID) == "" {
		return Job{}, errors.New("tenant id is required")
	}
	if strings.TrimSpace(params.Pickup.Address) == "" {
		return Job{}, errors.New("pickup address is required")
	}
	if strings.TrimSpace(params.Dropoff.Address) == "" {
		return Job{}, errors.New("dropoff address is required")
	}
	if params.CreatedAt.IsZero() || params.UpdatedAt.IsZero() {
		return Job{}, errors.New("created_at and updated_at are required")
	}
	if params.LoadWeightKg < 0 {
		return Job{}, errors.New("load_weight_kg cannot be negative")
	}
	if params.AmountNgn < 0 {
		return Job{}, errors.New("amount_ngn cannot be negative")
	}
	if params.LoadVolumeM3 < 0 {
		return Job{}, errors.New("load_volume_m3 cannot be negative")
	}
	if params.EstimatedServiceMinutes < 0 {
		return Job{}, errors.New("estimated_service_minutes cannot be negative")
	}

	if err := validateCargoDetails(params.JobCargoDetails); err != nil {
		return Job{}, err
	}

	priority, err := NormalizePriority(string(params.Priority))
	if err != nil {
		return Job{}, err
	}

	status := params.Status
	if status == "" {
		status = StatusCreated
	}
	if !isKnownStatus(status) {
		return Job{}, fmt.Errorf("unknown job status %q", status)
	}

	if err := validateTimeWindow(params.TimeWindow); err != nil {
		return Job{}, err
	}

	job := Job{
		ID:                      strings.TrimSpace(params.ID),
		Reference:               strings.TrimSpace(params.Reference),
		TenantID:                strings.TrimSpace(params.TenantID),
		Pickup:                  normalizeStop(params.Pickup),
		Dropoff:                 normalizeStop(params.Dropoff),
		Stops:                   normalizeStops(params.Stops),
		CargoType:               strings.TrimSpace(params.CargoType),
		CargoDescription:        strings.TrimSpace(params.CargoDescription),
		JobCargoDetails:         normalizeCargoDetails(params.JobCargoDetails),
		Attachments:             append([]JobAttachment{}, params.Attachments...),
		AmountNgn:               params.AmountNgn,
		Deadline:                normalizeOptionalTime(params.Deadline),
		RequiredVehicleType:     strings.TrimSpace(params.RequiredVehicleType),
		LoadWeightKg:            params.LoadWeightKg,
		LoadVolumeM3:            params.LoadVolumeM3,
		EstimatedServiceMinutes: params.EstimatedServiceMinutes,
		Priority:                priority,
		TimeWindow:              params.TimeWindow,
		Status:                  status,
		AssignedDriverID:        strings.TrimSpace(params.AssignedDriverID),
		AssignedDriverPhone:     strings.TrimSpace(params.AssignedDriverPhone),
		AssignedVehicleID:       strings.TrimSpace(params.AssignedVehicleID),
		CancellationReason:      strings.TrimSpace(params.CancellationReason),
		AcknowledgedAt:          params.AcknowledgedAt,
		DeliveredAt:             normalizeOptionalTime(params.DeliveredAt),
		Notes:                   append([]JobNote{}, params.Notes...),
		PODAttachments:          append([]JobPODAttachment{}, params.PODAttachments...),
		DriverStatusRequests:    append([]DriverStatusRequest{}, params.DriverStatusRequests...),
		Timeline:                append([]JobTimelineEntry{}, params.Timeline...),
		CreatedBy:               normalizeOptionalText(params.CreatedBy),
		CreatedAt:               params.CreatedAt.UTC(),
		UpdatedAt:               params.UpdatedAt.UTC(),
	}

	return job, nil
}

func NormalizePriority(value string) (JobPriority, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "medium", string(PriorityNormal):
		return PriorityNormal, nil
	case string(PriorityLow):
		return PriorityLow, nil
	case string(PriorityHigh):
		return PriorityHigh, nil
	case "urgent", "critical":
		return PriorityUrgent, nil
	default:
		return "", fmt.Errorf("priority must be one of low, normal, high, urgent")
	}
}
