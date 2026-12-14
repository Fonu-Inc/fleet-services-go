package application

import (
	"time"

	"github.com/truckmoov/services-go/internal/dispatch/domain"
)

type CreateJobCommand struct {
	TenantID                string
	JobID                   string
	Reference               string
	Pickup                  domain.JobStop
	Dropoff                 domain.JobStop
	Stops                   []domain.JobStop
	CargoType               string
	CargoDescription        string
	Cargo                   domain.JobCargoDetails
	InitialNote             string
	AmountNgn               float64
	Deadline                *time.Time
	RequiredVehicleType     string
	LoadWeightKg            float64
	LoadVolumeM3            float64
	EstimatedServiceMinutes int
	Priority                string
	TimeWindow              domain.JobTimeWindow
	CreatedBy               string
}

type UpdateJobSchedulingCommand struct {
	TenantID   string
	JobID      string
	Priority   *string
	TimeWindow *domain.JobTimeWindow
}

type AssignJobCommand struct {
	TenantID    string
	JobID       string
	DriverID    string
	DriverPhone string
	VehicleID   string
	Reason      string
}

type CancelJobCommand struct {
	TenantID string
	JobID    string
	Reason   string
}

type DeleteJobCommand struct {
	TenantID string
	JobID    string
}

type UpdateJobDetailsCommand struct {
	TenantID string
	JobID    string
	Patch    domain.JobDetailsPatch
}

type AcknowledgeJobCommand struct {
	TenantID string
	JobID    string
	DriverID string
}

type UpdateJobStatusCommand struct {
	TenantID string
	JobID    string
	Status   string
}

type DriverInstructionOutcome string

const (
	DriverInstructionSent    DriverInstructionOutcome = "sent"
	DriverInstructionFailed  DriverInstructionOutcome = "failed"
	DriverInstructionNotSent DriverInstructionOutcome = "not_sent"
)

type RecordDriverInstructionOutcomeCommand struct {
	TenantID string
	JobID    string
	DriverID string
	Outcome  DriverInstructionOutcome
	Channel  string
	Reason   string
}

type CreateDriverStatusRequestCommand struct {
	TenantID        string
	JobID           string
	DriverID        string
	DriverPhone     string
	Keyword         string
	RawMessage      string
	SourceMessageID string
	Channel         string
}

type ConfirmDriverStatusRequestCommand struct {
	TenantID    string
	JobID       string
	RequestID   string
	ConfirmedBy string
}

type AddJobPODAttachmentCommand struct {
	TenantID   string
	JobID      string
	Kind       string
	URL        string
	UploadedBy string
}

type AddJobNoteCommand struct {
	TenantID string
	JobID    string
	Text     string
	AuthorID string
}

type ListJobsFilter struct {
	Status    string
	Query     string
	DriverID  string
	VehicleID string
	// Optional range/date filters for the Dispatch Center "Only show
	// shipments by..." panel. Weight bounds are in kilograms (the handler
	// converts the tons the UI submits). nil means "not filtering on it".
	WeightFromKg *float64
	WeightToKg   *float64
	AmountFrom   *float64
	AmountTo     *float64
	Deadline     *time.Time
	// CreatedFrom is inclusive, CreatedTo exclusive; nil means unbounded.
	CreatedFrom *time.Time
	CreatedTo   *time.Time
	// DeadlineFrom/DeadlineTo bound the deadline instant inclusively, so a
	// client can ask for its own local day instead of the UTC day Deadline uses.
	DeadlineFrom *time.Time
	DeadlineTo   *time.Time
}
