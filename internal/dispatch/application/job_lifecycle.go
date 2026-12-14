package application

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/truckmoov/services-go/internal/dispatch/domain"
)

var (
	ErrJobNotFound      = domain.ErrJobNotFound
	ErrJobChanged       = domain.ErrJobChanged
	ErrJobAlreadyExists = errors.New("job already exists")
)

type JobRepository interface {
	Save(job domain.Job) error
	FindByTenantAndID(tenantID, id string) (domain.Job, error)
	FindByTenant(tenantID string) ([]domain.Job, error)
	Delete(tenantID, id string) error
}

type JobStatusChangedEmitter interface {
	Execute(ctx context.Context, command PublishJobStatusChangedCommand) (PublishJobStatusChangedResult, error)
}

// DriverInstructionNotifier asks the notification service to message the
// job's assigned driver. It only queues the request: whether the message
// reached the driver is reported back through RecordDriverInstructionOutcome.
type DriverInstructionNotifier interface {
	NotifyJobInstruction(ctx context.Context, job domain.Job, message string) error
}

var (
	ErrDriverStatusRequestNotFound     = domain.ErrDriverStatusRequestNotFound
	ErrDriverInstructionOutcomeInvalid = errors.New("outcome must be sent, failed or not_sent")
)

type JobLifecycleUseCase struct {
	repository    JobRepository
	statusEmitter JobStatusChangedEmitter
	notifier      DriverInstructionNotifier
	clock         Clock
	idGenerator   IDGenerator
	defaultTenant string
	estimator     RouteEstimator
	fleet         FleetDirectory
}

// WithRouteEstimator enables punctuality capture on delivery. Optional: without
// it a delivered job still records deadline adherence, just with no traffic
// allowance.
func (u *JobLifecycleUseCase) WithRouteEstimator(estimator RouteEstimator) *JobLifecycleUseCase {
	u.estimator = estimator
	return u
}

// WithFleetDirectory makes assignment refuse a driver or vehicle fleet does
// not know in the job's tenant.
func (u *JobLifecycleUseCase) WithFleetDirectory(fleet FleetDirectory) *JobLifecycleUseCase {
	u.fleet = fleet
	return u
}

func NewJobLifecycleUseCase(
	repository JobRepository,
	statusEmitter JobStatusChangedEmitter,
	notifier DriverInstructionNotifier,
	clock Clock,
	idGenerator IDGenerator,
	defaultTenant string,
) *JobLifecycleUseCase {
	return &JobLifecycleUseCase{
		repository:    repository,
		statusEmitter: statusEmitter,
		notifier:      notifier,
		clock:         clock,
		idGenerator:   idGenerator,
		defaultTenant: defaultTenant,
	}
}

func (u *JobLifecycleUseCase) CreateJob(ctx context.Context, command CreateJobCommand) (domain.Job, error) {
	now := u.clock.Now().UTC()
	tenantID := u.resolveTenant(command.TenantID)
	priority, err := domain.NormalizePriority(command.Priority)
	if err != nil {
		return domain.Job{}, err
	}

	jobID, err := u.newJobID(tenantID, command.JobID)
	if err != nil {
		return domain.Job{}, err
	}
	reference := strings.TrimSpace(command.Reference)
	if reference == "" {
		reference = jobID
	}

	timeWindow := command.TimeWindow
	if timeWindow.DropoffEnd == nil && command.Deadline != nil {
		deadlineUTC := command.Deadline.UTC()
		timeWindow.DropoffEnd = &deadlineUTC
	}

	status := domain.StatusCreated
	timeline := []domain.JobTimelineEntry{
		{
			ID:         u.idGenerator.New(),
			Type:       "job_created",
			Summary:    "Job created with pickup/dropoff details",
			OccurredAt: now,
		},
	}

	notes := make([]domain.JobNote, 0)
	if initialNote := strings.TrimSpace(command.InitialNote); initialNote != "" {
		noteID := u.idGenerator.New()
		notes = append(notes, domain.JobNote{
			ID:        noteID,
			Text:      initialNote,
			CreatedAt: now,
		})
		timeline = append(timeline, domain.JobTimelineEntry{
			ID:         u.idGenerator.New(),
			Type:       "job_note_added",
			Summary:    "Dispatcher note added to job",
			OccurredAt: now,
			Metadata: map[string]string{
				"note_id": noteID,
			},
		})
	}

	job, err := domain.NewJob(domain.Job{
		ID:                      jobID,
		Reference:               reference,
		TenantID:                tenantID,
		Pickup:                  command.Pickup,
		Dropoff:                 command.Dropoff,
		Stops:                   command.Stops,
		CargoType:               command.CargoType,
		CargoDescription:        command.CargoDescription,
		JobCargoDetails:         command.Cargo,
		AmountNgn:               command.AmountNgn,
		Deadline:                command.Deadline,
		RequiredVehicleType:     command.RequiredVehicleType,
		LoadWeightKg:            command.LoadWeightKg,
		LoadVolumeM3:            command.LoadVolumeM3,
		EstimatedServiceMinutes: command.EstimatedServiceMinutes,
		Priority:                priority,
		TimeWindow:              timeWindow,
		Status:                  status,
		CreatedBy:               &command.CreatedBy,
		CreatedAt:               now,
		UpdatedAt:               now,
		Timeline:                timeline,
		Notes:                   notes,
		PODAttachments:          make([]domain.JobPODAttachment, 0),
	})
	if err != nil {
		return domain.Job{}, err
	}

	if err := u.repository.Save(job); err != nil {
		return domain.Job{}, fmt.Errorf("save job: %w", err)
	}

	return job, nil
}

// newJobID refuses a caller-chosen id already in use: saving would overwrite
// that job, its history and its creator.
func (u *JobLifecycleUseCase) newJobID(tenantID, requested string) (string, error) {
	jobID := strings.TrimSpace(requested)
	if jobID == "" {
		return u.idGenerator.New(), nil
	}
	_, err := u.repository.FindByTenantAndID(tenantID, jobID)
	if err == nil {
		return "", ErrJobAlreadyExists
	}
	if !errors.Is(err, ErrJobNotFound) {
		return "", fmt.Errorf("check job id: %w", err)
	}
	return jobID, nil
}

func (u *JobLifecycleUseCase) UpdateScheduling(_ context.Context, command UpdateJobSchedulingCommand) (domain.Job, error) {
	job, err := u.findJobForTenant(command.TenantID, command.JobID)
	if err != nil {
		return domain.Job{}, err
	}

	patch := domain.SchedulingPatch{TimeWindow: command.TimeWindow}
	if command.Priority != nil {
		priority, err := domain.NormalizePriority(*command.Priority)
		if err != nil {
			return domain.Job{}, err
		}
		patch.Priority = &priority
	}

	updatedJob, err := job.SetScheduling(patch, u.clock.Now(), u.idGenerator.New())
	if err != nil {
		return domain.Job{}, err
	}
	if err := u.repository.Save(updatedJob); err != nil {
		return domain.Job{}, fmt.Errorf("save job scheduling: %w", err)
	}
	return updatedJob, nil
}

func (u *JobLifecycleUseCase) UpdateDetails(_ context.Context, command UpdateJobDetailsCommand) (domain.Job, error) {
	job, err := u.findJobForTenant(command.TenantID, command.JobID)
	if err != nil {
		return domain.Job{}, err
	}

	updatedJob, err := job.PatchDetails(command.Patch, u.clock.Now(), u.idGenerator.New())
	if err != nil {
		return domain.Job{}, err
	}
	if err := u.repository.Save(updatedJob); err != nil {
		return domain.Job{}, fmt.Errorf("save job details: %w", err)
	}
	return updatedJob, nil
}

func (u *JobLifecycleUseCase) DeleteJob(_ context.Context, command DeleteJobCommand) error {
	if _, err := u.findJobForTenant(command.TenantID, command.JobID); err != nil {
		return err
	}
	resolvedTenant := u.resolveTenant(command.TenantID)
	if err := u.repository.Delete(resolvedTenant, strings.TrimSpace(command.JobID)); err != nil {
		return fmt.Errorf("delete job: %w", err)
	}
	return nil
}

func (u *JobLifecycleUseCase) AssignJob(ctx context.Context, command AssignJobCommand) (domain.Job, error) {
	job, err := u.findJobForTenant(command.TenantID, command.JobID)
	if err != nil {
		return domain.Job{}, err
	}

	updatedJob, err := job.Assign(command.DriverID, command.DriverPhone, command.VehicleID, u.clock.Now(), u.idGenerator.New())
	if err != nil {
		return domain.Job{}, err
	}
	if err := verifyAssignees(ctx, u.fleet, job.TenantID, command.DriverID, command.VehicleID); err != nil {
		return domain.Job{}, err
	}
	if err := verifyMaintenance(ctx, u.fleet, job.TenantID, command.VehicleID, job.AssignedVehicleID); err != nil {
		return domain.Job{}, err
	}

	if err := u.repository.Save(updatedJob); err != nil {
		return domain.Job{}, fmt.Errorf("save assigned job: %w", err)
	}
	// instructDriver may save again, so it needs the version just stored.
	updatedJob.Version++
	return u.announceAssignment(ctx, job, updatedJob, command.Reason), nil
}

func (u *JobLifecycleUseCase) CancelJob(ctx context.Context, command CancelJobCommand) (domain.Job, error) {
	job, err := u.findJobForTenant(command.TenantID, command.JobID)
	if err != nil {
		return domain.Job{}, err
	}

	previousStatus := job.Status
	updatedJob, err := job.Cancel(command.Reason, u.clock.Now(), u.idGenerator.New())
	if err != nil {
		return domain.Job{}, err
	}
	if err := u.repository.Save(updatedJob); err != nil {
		return domain.Job{}, fmt.Errorf("save cancelled job: %w", err)
	}

	u.emitStatusChanged(ctx, previousStatus, updatedJob, updatedJob.CancellationReason)

	return updatedJob, nil
}

func (u *JobLifecycleUseCase) AcknowledgeJob(_ context.Context, command AcknowledgeJobCommand) (domain.Job, error) {
	job, err := u.findJobForTenant(command.TenantID, command.JobID)
	if err != nil {
		return domain.Job{}, err
	}

	updatedJob, err := job.Acknowledge(command.DriverID, u.clock.Now(), u.idGenerator.New())
	if err != nil {
		return domain.Job{}, err
	}
	if err := u.repository.Save(updatedJob); err != nil {
		return domain.Job{}, fmt.Errorf("save acknowledged job: %w", err)
	}

	return updatedJob, nil
}

func (u *JobLifecycleUseCase) UpdateJobStatus(ctx context.Context, command UpdateJobStatusCommand) (domain.Job, error) {
	job, err := u.findJobForTenant(command.TenantID, command.JobID)
	if err != nil {
		return domain.Job{}, err
	}

	status, err := domain.NormalizeStatus(command.Status)
	if err != nil {
		return domain.Job{}, err
	}

	previousStatus := job.Status
	completedAt := u.clock.Now()
	updatedJob, err := job.UpdateStatus(status, completedAt, u.idGenerator.New())
	if err != nil {
		return domain.Job{}, err
	}
	if updatedJob.Status == domain.StatusDelivered && updatedJob.Punctuality == nil {
		updatedJob.Punctuality = BuildJobPunctuality(ctx, updatedJob, completedAt, u.estimator)
	}
	if err := u.repository.Save(updatedJob); err != nil {
		return domain.Job{}, fmt.Errorf("save job status: %w", err)
	}

	u.emitStatusChanged(ctx, previousStatus, updatedJob, "")

	return updatedJob, nil
}

func (u *JobLifecycleUseCase) AddPODAttachment(_ context.Context, command AddJobPODAttachmentCommand) (domain.Job, error) {
	job, err := u.findJobForTenant(command.TenantID, command.JobID)
	if err != nil {
		return domain.Job{}, err
	}

	updatedJob, err := job.AddPODAttachment(
		domain.JobPODAttachment{
			ID:         u.idGenerator.New(),
			Kind:       command.Kind,
			URL:        command.URL,
			UploadedBy: command.UploadedBy,
		},
		u.clock.Now(),
		u.idGenerator.New(),
	)
	if err != nil {
		return domain.Job{}, err
	}
	if err := u.repository.Save(updatedJob); err != nil {
		return domain.Job{}, fmt.Errorf("save pod attachment: %w", err)
	}
	return updatedJob, nil
}

func (u *JobLifecycleUseCase) AddNote(_ context.Context, command AddJobNoteCommand) (domain.Job, error) {
	job, err := u.findJobForTenant(command.TenantID, command.JobID)
	if err != nil {
		return domain.Job{}, err
	}

	updatedJob, err := job.AddNote(
		domain.JobNote{
			ID:       u.idGenerator.New(),
			Text:     command.Text,
			AuthorID: command.AuthorID,
		},
		u.clock.Now(),
		u.idGenerator.New(),
	)
	if err != nil {
		return domain.Job{}, err
	}
	if err := u.repository.Save(updatedJob); err != nil {
		return domain.Job{}, fmt.Errorf("save note: %w", err)
	}
	return updatedJob, nil
}

func (u *JobLifecycleUseCase) findJobForTenant(tenantID, jobID string) (domain.Job, error) {
	resolvedTenant := u.resolveTenant(tenantID)
	return u.repository.FindByTenantAndID(resolvedTenant, strings.TrimSpace(jobID))
}

func (u *JobLifecycleUseCase) resolveTenant(tenantID string) string {
	resolved := strings.TrimSpace(tenantID)
	if resolved == "" {
		return u.defaultTenant
	}
	return resolved
}

// emitStatusChanged is best effort: the job is already saved.
func (u *JobLifecycleUseCase) emitStatusChanged(ctx context.Context, previous domain.JobStatus, job domain.Job, reason string) {
	if u.statusEmitter == nil {
		return
	}
	command := PublishJobStatusChangedCommand{
		TenantID:          job.TenantID,
		JobID:             job.ID,
		PreviousStatus:    string(previous),
		NewStatus:         string(job.Status),
		AssignedDriverID:  job.AssignedDriverID,
		AssignedVehicleID: job.AssignedVehicleID,
		Reason:            reason,
	}
	if _, err := u.statusEmitter.Execute(ctx, command); err != nil {
		slog.ErrorContext(ctx, "job_status_changed_publish_failed", "job_id", command.JobID, "status", command.NewStatus, "error", err)
	}
}
