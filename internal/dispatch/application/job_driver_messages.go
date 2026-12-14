package application

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/truckmoov/services-go/internal/dispatch/domain"
)

// announceAssignment emits the status event when the status or the driver
// changed, and instructs the driver only when they are new to the job: the
// instruction says nothing about the vehicle.
func (u *JobLifecycleUseCase) announceAssignment(ctx context.Context, before, after domain.Job, reason string) domain.Job {
	driverChanged := after.DriverChangedFrom(before)
	if after.Status != before.Status || driverChanged {
		u.emitStatusChanged(ctx, before.Status, after, strings.TrimSpace(reason))
	}
	if !driverChanged {
		return after
	}
	return u.instructDriver(ctx, after)
}

// instructDriver is best effort: assignment never fails because messaging is
// unavailable. Nothing is written to the timeline here, because nothing has
// reached the driver yet; the notification service reports the real outcome.
func (u *JobLifecycleUseCase) instructDriver(ctx context.Context, job domain.Job) domain.Job {
	if u.notifier == nil {
		return job
	}
	if err := u.notifier.NotifyJobInstruction(ctx, job, buildDriverInstructionMessage(job)); err != nil {
		slog.WarnContext(ctx, "driver_instruction_queue_failed", "job_id", job.ID, "error", err)
		return u.saveInstructionOutcome(ctx, job, job.MarkDriverInstructionNotSent("whatsapp", "the message could not be queued", u.clock.Now(), u.idGenerator.New()))
	}
	return job
}

// ResendDriverInstruction asks again for the assigned driver to be messaged,
// for when the first attempt failed or never had a number to send to. Only an
// assigned job qualifies: after that the driver already has the job.
func (u *JobLifecycleUseCase) ResendDriverInstruction(ctx context.Context, tenantID, jobID string) (domain.Job, error) {
	job, err := u.findJobForTenant(tenantID, jobID)
	if err != nil {
		return domain.Job{}, err
	}
	if job.Status != domain.StatusAssigned || job.AssignedDriverID == "" {
		return domain.Job{}, ErrJobInstructionStatusNotSendable
	}
	return u.instructDriver(ctx, job), nil
}

func (u *JobLifecycleUseCase) saveInstructionOutcome(ctx context.Context, fallback, updated domain.Job) domain.Job {
	if err := u.repository.Save(updated); err != nil {
		slog.ErrorContext(ctx, "driver_instruction_outcome_save_failed", "job_id", updated.ID, "error", err)
		return fallback
	}
	return updated
}

// RecordDriverInstructionOutcome writes what happened to a driver instruction
// on the timeline. An outcome for a driver who is no longer assigned is
// refused, so a late report cannot decorate the new driver's history.
func (u *JobLifecycleUseCase) RecordDriverInstructionOutcome(_ context.Context, command RecordDriverInstructionOutcomeCommand) (domain.Job, error) {
	job, err := u.findJobForTenant(command.TenantID, command.JobID)
	if err != nil {
		return domain.Job{}, err
	}
	if strings.TrimSpace(command.DriverID) != job.AssignedDriverID {
		return domain.Job{}, ErrJobInstructionDriverMismatch
	}

	now, timelineID := u.clock.Now(), u.idGenerator.New()
	var updated domain.Job
	switch command.Outcome {
	case DriverInstructionSent:
		updated = job.MarkDriverInstructionSent(command.Channel, now, timelineID)
	case DriverInstructionFailed:
		updated = job.MarkDriverInstructionFailed(command.Channel, command.Reason, now, timelineID)
	case DriverInstructionNotSent:
		updated = job.MarkDriverInstructionNotSent(command.Channel, command.Reason, now, timelineID)
	default:
		return domain.Job{}, ErrDriverInstructionOutcomeInvalid
	}
	if err := u.repository.Save(updated); err != nil {
		return domain.Job{}, fmt.Errorf("save driver instruction outcome: %w", err)
	}
	return updated, nil
}

func (u *JobLifecycleUseCase) CreateDriverStatusRequest(_ context.Context, command CreateDriverStatusRequestCommand) (domain.Job, domain.DriverStatusRequest, error) {
	job, err := u.findJobForTenant(command.TenantID, command.JobID)
	if err != nil {
		return domain.Job{}, domain.DriverStatusRequest{}, err
	}

	requestedStatus, err := parseDriverStatusKeyword(command.Keyword)
	if err != nil {
		return domain.Job{}, domain.DriverStatusRequest{}, err
	}

	updatedJob, request, err := job.ReportDriverStatusRequest(
		requestedStatus,
		command.DriverID,
		command.DriverPhone,
		command.Keyword,
		command.RawMessage,
		command.SourceMessageID,
		firstNonEmpty(command.Channel, "whatsapp"),
		u.clock.Now(),
		u.idGenerator.New(),
		u.idGenerator.New(),
	)
	if err != nil {
		return domain.Job{}, domain.DriverStatusRequest{}, err
	}
	if err := u.repository.Save(updatedJob); err != nil {
		return domain.Job{}, domain.DriverStatusRequest{}, fmt.Errorf("save driver status request: %w", err)
	}

	return updatedJob, request, nil
}

func (u *JobLifecycleUseCase) ConfirmDriverStatusRequest(ctx context.Context, command ConfirmDriverStatusRequestCommand) (domain.Job, domain.DriverStatusRequest, error) {
	job, err := u.findJobForTenant(command.TenantID, command.JobID)
	if err != nil {
		return domain.Job{}, domain.DriverStatusRequest{}, err
	}

	previousStatus := job.Status
	updatedJob, request, err := job.ConfirmDriverStatusRequest(
		command.RequestID,
		command.ConfirmedBy,
		u.clock.Now(),
		u.idGenerator.New(),
		u.idGenerator.New(),
	)
	if err != nil {
		return domain.Job{}, domain.DriverStatusRequest{}, err
	}
	if err := u.repository.Save(updatedJob); err != nil {
		return domain.Job{}, domain.DriverStatusRequest{}, fmt.Errorf("save confirmed driver status request: %w", err)
	}

	u.emitStatusChanged(ctx, previousStatus, updatedJob, "")

	return updatedJob, request, nil
}

func buildDriverInstructionMessage(job domain.Job) string {
	jobIdentifier := job.ID
	if strings.TrimSpace(job.Reference) != "" {
		jobIdentifier = job.Reference
	}
	return fmt.Sprintf(
		"New job %s assigned. Pickup: %s. Dropoff: %s. Priority: %s.",
		jobIdentifier,
		job.Pickup.Address,
		job.Dropoff.Address,
		job.Priority,
	)
}

func parseDriverStatusKeyword(raw string) (domain.JobStatus, error) {
	normalized := strings.ToLower(strings.TrimSpace(raw))
	normalized = strings.NewReplacer("_", "", "-", "", " ", "").Replace(normalized)
	switch normalized {
	case "enroute":
		return domain.StatusEnRoute, nil
	case "arrived":
		return domain.StatusArrived, nil
	case "loaded":
		return domain.StatusLoaded, nil
	case "delivered":
		return domain.StatusDelivered, nil
	default:
		return "", fmt.Errorf("unsupported driver status keyword %q", raw)
	}
}
