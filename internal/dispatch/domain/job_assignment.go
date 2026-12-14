package domain

import (
	"errors"
	"strings"
	"time"
)

func (j Job) Assign(driverID, driverPhone, vehicleID string, now time.Time, timelineID string) (Job, error) {
	driverID = strings.TrimSpace(driverID)
	driverPhone = strings.TrimSpace(driverPhone)
	vehicleID = strings.TrimSpace(vehicleID)
	if driverID == "" && vehicleID == "" {
		return Job{}, errors.New("driver id or vehicle id is required")
	}
	if j.Status == StatusCancelled || j.Status == StatusDelivered {
		return Job{}, errors.New("cannot assign a completed/cancelled job")
	}

	updated := j
	updated.applyAssignment(driverID, driverPhone, vehicleID)
	// Assigned means a driver has been told. A vehicle alone, or the same
	// driver again, leaves the status where it was.
	if updated.DriverChangedFrom(j) {
		updated.Status = StatusAssigned
		updated.releaseDriverState()
	}
	updated.UpdatedAt = now.UTC()

	eventType, summary := assignmentEvent(j, updated)
	if eventType == "" {
		return updated, nil
	}
	updated.appendTimeline(JobTimelineEntry{
		ID:         strings.TrimSpace(timelineID),
		Type:       eventType,
		Summary:    summary,
		OccurredAt: now.UTC(),
		Metadata: map[string]string{
			"driver_id":           updated.AssignedDriverID,
			"driver_phone":        updated.AssignedDriverPhone,
			"vehicle_id":          updated.AssignedVehicleID,
			"previous_driver_id":  j.AssignedDriverID,
			"previous_vehicle_id": j.AssignedVehicleID,
		},
	})
	return updated, nil
}

// DriverChangedFrom reports whether the job now has a different driver than
// before: newly assigned or replaced.
func (j Job) DriverChangedFrom(before Job) bool {
	return j.AssignedDriverID != before.AssignedDriverID
}

func (j *Job) releaseDriverState() {
	j.AcknowledgedAt = nil
	kept := make([]DriverStatusRequest, 0, len(j.DriverStatusRequests))
	for _, request := range j.DriverStatusRequests {
		if request.State != DriverStatusRequestPending {
			kept = append(kept, request)
		}
	}
	j.DriverStatusRequests = kept
}

func (j *Job) clearAssignment() {
	j.AssignedDriverID = ""
	j.AssignedDriverPhone = ""
	j.AssignedVehicleID = ""
	j.DriverStatusRequests = []DriverStatusRequest{}
	j.AcknowledgedAt = nil
	j.Status = StatusCreated
}

func (j *Job) applyAssignment(driverID, driverPhone, vehicleID string) {
	if driverID != "" {
		// A new driver never inherits the previous driver's phone.
		if driverPhone != "" || driverID != j.AssignedDriverID {
			j.AssignedDriverPhone = driverPhone
		}
		j.AssignedDriverID = driverID
	}
	if vehicleID != "" {
		j.AssignedVehicleID = vehicleID
	}
}

// assignmentEvent names what an assignment changed. A driver change wins over
// a vehicle change; nothing changed means no timeline entry.
func assignmentEvent(before, after Job) (string, string) {
	vehicleChanged := after.AssignedVehicleID != before.AssignedVehicleID
	switch {
	case after.DriverChangedFrom(before) && before.AssignedDriverID == "":
		return "job_assigned", "Job assigned to driver/vehicle"
	case after.DriverChangedFrom(before):
		return "job_reassigned", "Job reassigned to a new driver/vehicle"
	case vehicleChanged && before.AssignedVehicleID == "":
		return "vehicle_assigned", "Vehicle assigned"
	case vehicleChanged:
		return "vehicle_assigned", "Vehicle changed"
	default:
		return "", ""
	}
}

func (j Job) Cancel(reason string, now time.Time, timelineID string) (Job, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return Job{}, errors.New("cancellation reason is required")
	}
	if j.Status == StatusCancelled {
		return Job{}, errors.New("job is already cancelled")
	}
	if j.Status == StatusDelivered {
		return Job{}, errors.New("cannot cancel a delivered job")
	}

	updated := j
	updated.Status = StatusCancelled
	updated.CancellationReason = reason
	updated.UpdatedAt = now.UTC()
	updated.appendTimeline(JobTimelineEntry{
		ID:         strings.TrimSpace(timelineID),
		Type:       "job_cancelled",
		Summary:    "Job cancelled",
		OccurredAt: now.UTC(),
		Metadata: map[string]string{
			"reason": reason,
		},
	})
	return updated, nil
}

func (j Job) Acknowledge(driverID string, now time.Time, timelineID string) (Job, error) {
	driverID = strings.TrimSpace(driverID)
	if j.Status == StatusCancelled {
		return Job{}, errors.New("cannot acknowledge a cancelled job")
	}
	if j.AssignedDriverID == "" {
		return Job{}, errors.New("job has no assigned driver")
	}
	if driverID != "" && driverID != j.AssignedDriverID {
		return Job{}, errors.New("acknowledgement must come from the assigned driver")
	}

	updated := j
	ackTime := now.UTC()
	updated.AcknowledgedAt = &ackTime
	updated.UpdatedAt = ackTime
	updated.appendTimeline(JobTimelineEntry{
		ID:         strings.TrimSpace(timelineID),
		Type:       "job_acknowledged",
		Summary:    "Driver acknowledged job instruction",
		OccurredAt: ackTime,
		Metadata: map[string]string{
			"driver_id": updated.AssignedDriverID,
		},
	})
	return updated, nil
}

func (j Job) MarkDriverInstructionSent(channel string, now time.Time, timelineID string) Job {
	return j.recordInstructionOutcome("driver_instruction_sent", "Driver instruction delivered", channel, "", now, timelineID)
}

func (j Job) MarkDriverInstructionFailed(channel, reason string, now time.Time, timelineID string) Job {
	return j.recordInstructionOutcome("driver_instruction_failed", "Driver instruction not delivered", channel, reason, now, timelineID)
}

func (j Job) MarkDriverInstructionNotSent(channel, reason string, now time.Time, timelineID string) Job {
	return j.recordInstructionOutcome("driver_instruction_not_sent", "Driver instruction not sent", channel, reason, now, timelineID)
}

func (j Job) recordInstructionOutcome(entryType, summary, channel, reason string, now time.Time, timelineID string) Job {
	updated := j
	updated.UpdatedAt = now.UTC()
	metadata := map[string]string{
		"channel":   strings.TrimSpace(channel),
		"driver_id": updated.AssignedDriverID,
	}
	if reason = strings.TrimSpace(reason); reason != "" {
		metadata["reason"] = reason
	}
	updated.appendTimeline(JobTimelineEntry{
		ID:         strings.TrimSpace(timelineID),
		Type:       entryType,
		Summary:    summary,
		OccurredAt: now.UTC(),
		Metadata:   metadata,
	})
	return updated
}

// TransferToCarrier hands operational ownership of the job to another tenant.
//
// This is what "accepting an offer assigns the job" means concretely: the job
// becomes the carrier's to dispatch. It does not pick a driver or vehicle —
// the carrier has neither yet, and choosing one is their own dispatcher's job
// afterwards through the ordinary Assign flow. Conflating the two would need a
// driver selected before the carrier has even seen the job. The previous
// owner's driver and vehicle ids mean nothing in the carrier's fleet, so they
// are cleared and the job goes back to created.
func (j Job) TransferToCarrier(carrierTenantID string, carrierRateNgn float64, now time.Time, timelineID string) (Job, error) {
	carrierTenantID = strings.TrimSpace(carrierTenantID)
	if carrierTenantID == "" {
		return Job{}, errors.New("carrier tenant id is required")
	}
	if j.Status == StatusCancelled || j.Status == StatusDelivered {
		return Job{}, errors.New("cannot transfer a completed/cancelled job")
	}
	if j.TenantID == carrierTenantID {
		return Job{}, errors.New("job already belongs to this tenant")
	}

	updated := j
	updated.TenantID = carrierTenantID
	updated.clearAssignment()
	updated.redactForCarrier(carrierRateNgn)
	updated.UpdatedAt = now.UTC()
	updated.appendTimeline(JobTimelineEntry{
		ID:         strings.TrimSpace(timelineID),
		Type:       "job_offer_accepted",
		Summary:    "Job accepted via offer and handed to the carrier",
		OccurredAt: now.UTC(),
		Metadata: map[string]string{
			"carrier_tenant_id": carrierTenantID,
		},
	})
	return updated, nil
}

// redactForCarrier drops everything the offering tenant keeps internal: its
// price, notes, history, proofs and author. The carrier is paid its offered rate.
func (j *Job) redactForCarrier(carrierRateNgn float64) {
	j.AmountNgn = carrierRateNgn
	j.Notes = []JobNote{}
	j.Timeline = []JobTimelineEntry{}
	j.PODAttachments = []JobPODAttachment{}
	j.Attachments = []JobAttachment{}
	j.Punctuality = nil
	j.CreatedBy = nil
}
