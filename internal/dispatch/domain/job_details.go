package domain

import (
	"errors"
	"strings"
	"time"
)

type SchedulingPatch struct {
	Priority   *JobPriority
	TimeWindow *JobTimeWindow
}

func (j Job) SetScheduling(patch SchedulingPatch, now time.Time, timelineID string) (Job, error) {
	if j.Status == StatusCancelled || j.Status == StatusDelivered {
		return Job{}, errors.New("cannot update scheduling for completed/cancelled job")
	}
	if patch.Priority == nil && patch.TimeWindow == nil {
		return Job{}, errors.New("priority or time_window is required")
	}
	if patch.TimeWindow != nil {
		if err := validateTimeWindow(*patch.TimeWindow); err != nil {
			return Job{}, err
		}
	}

	updated := j
	if patch.Priority != nil {
		updated.Priority = *patch.Priority
	}
	if patch.TimeWindow != nil {
		updated.TimeWindow = *patch.TimeWindow
	}
	updated.UpdatedAt = now.UTC()
	updated.appendTimeline(JobTimelineEntry{
		ID:         strings.TrimSpace(timelineID),
		Type:       "scheduling_updated",
		Summary:    "Priority/time window updated",
		OccurredAt: now.UTC(),
		Metadata: map[string]string{
			"priority": string(updated.Priority),
		},
	})
	return updated, nil
}

type JobDetailsUpdate struct {
	Pickup           JobStop
	Dropoff          JobStop
	Stops            []JobStop
	CargoType        string
	CargoDescription string
	AmountNgn        float64
	Deadline         *time.Time
	LoadWeightKg     float64
	LoadVolumeM3     float64
	Cargo            JobCargoDetails
	VehicleType      string
}

// JobDetailsPatch carries only the fields a caller sent. Nil keeps the job's
// current value.
type JobDetailsPatch struct {
	Pickup           *JobStop
	Dropoff          *JobStop
	Stops            *[]JobStop
	CargoType        *string
	CargoDescription *string
	AmountNgn        *float64
	Deadline         *time.Time
	ClearDeadline    bool
	LoadWeightKg     *float64
	LoadVolumeM3     *float64
	Cargo            *JobCargoDetails
	VehicleType      *string
}

func (j Job) PatchDetails(patch JobDetailsPatch, now time.Time, timelineID string) (Job, error) {
	return j.UpdateDetails(patch.over(j.details()), now, timelineID)
}

func (j Job) details() JobDetailsUpdate {
	return JobDetailsUpdate{
		Pickup:           j.Pickup,
		Dropoff:          j.Dropoff,
		Stops:            j.Stops,
		CargoType:        j.CargoType,
		CargoDescription: j.CargoDescription,
		AmountNgn:        j.AmountNgn,
		Deadline:         j.Deadline,
		LoadWeightKg:     j.LoadWeightKg,
		LoadVolumeM3:     j.LoadVolumeM3,
		Cargo:            j.JobCargoDetails,
		VehicleType:      j.RequiredVehicleType,
	}
}

func (p JobDetailsPatch) over(base JobDetailsUpdate) JobDetailsUpdate {
	merged := base
	setIfSent(&merged.Pickup, p.Pickup)
	setIfSent(&merged.Dropoff, p.Dropoff)
	setIfSent(&merged.Stops, p.Stops)
	setIfSent(&merged.CargoType, p.CargoType)
	setIfSent(&merged.CargoDescription, p.CargoDescription)
	setIfSent(&merged.AmountNgn, p.AmountNgn)
	setIfSent(&merged.LoadWeightKg, p.LoadWeightKg)
	setIfSent(&merged.LoadVolumeM3, p.LoadVolumeM3)
	setIfSent(&merged.Cargo, p.Cargo)
	setIfSent(&merged.VehicleType, p.VehicleType)
	if p.Deadline != nil {
		merged.Deadline = p.Deadline
	}
	if p.ClearDeadline {
		merged.Deadline = nil
	}
	return merged
}

func setIfSent[T any](target *T, sent *T) {
	if sent != nil {
		*target = *sent
	}
}

func (j Job) UpdateDetails(update JobDetailsUpdate, now time.Time, timelineID string) (Job, error) {
	if j.Status == StatusCancelled || j.Status == StatusDelivered {
		return Job{}, errors.New("cannot edit a completed/cancelled job")
	}
	if strings.TrimSpace(update.Pickup.Address) == "" {
		return Job{}, errors.New("pickup address is required")
	}
	if strings.TrimSpace(update.Dropoff.Address) == "" {
		return Job{}, errors.New("dropoff address is required")
	}
	if update.AmountNgn < 0 {
		return Job{}, errors.New("amount_ngn cannot be negative")
	}
	if update.LoadWeightKg < 0 {
		return Job{}, errors.New("load_weight_kg cannot be negative")
	}
	if update.LoadVolumeM3 < 0 {
		return Job{}, errors.New("load_volume_m3 cannot be negative")
	}
	if err := validateCargoDetails(update.Cargo); err != nil {
		return Job{}, err
	}

	updated := j
	updated.Pickup = normalizeStop(update.Pickup)
	updated.Dropoff = normalizeStop(update.Dropoff)
	updated.Stops = normalizeStops(update.Stops)
	updated.CargoType = strings.TrimSpace(update.CargoType)
	updated.CargoDescription = strings.TrimSpace(update.CargoDescription)
	updated.AmountNgn = update.AmountNgn
	updated.Deadline = normalizeOptionalTime(update.Deadline)
	updated.LoadWeightKg = update.LoadWeightKg
	updated.LoadVolumeM3 = update.LoadVolumeM3
	updated.JobCargoDetails = normalizeCargoDetails(update.Cargo)
	updated.RequiredVehicleType = strings.TrimSpace(update.VehicleType)
	updated.UpdatedAt = now.UTC()
	updated.appendTimeline(JobTimelineEntry{
		ID:         strings.TrimSpace(timelineID),
		Type:       "job_details_updated",
		Summary:    "Job details updated",
		OccurredAt: now.UTC(),
	})
	return updated, nil
}

func (j Job) AddPODAttachment(attachment JobPODAttachment, now time.Time, timelineID string) (Job, error) {
	if j.Status != StatusDelivered {
		return Job{}, errors.New("proof-of-delivery attachments are allowed only after delivery")
	}
	if strings.TrimSpace(attachment.ID) == "" {
		return Job{}, errors.New("attachment id is required")
	}
	if strings.TrimSpace(attachment.Kind) == "" {
		return Job{}, errors.New("attachment kind is required")
	}
	if strings.TrimSpace(attachment.URL) == "" {
		return Job{}, errors.New("attachment url is required")
	}

	updated := j
	attachment.ID = strings.TrimSpace(attachment.ID)
	attachment.Kind = strings.TrimSpace(attachment.Kind)
	attachment.URL = strings.TrimSpace(attachment.URL)
	attachment.UploadedBy = strings.TrimSpace(attachment.UploadedBy)
	attachment.UploadedAt = now.UTC()
	updated.PODAttachments = append(updated.PODAttachments, attachment)
	updated.UpdatedAt = now.UTC()
	updated.appendTimeline(JobTimelineEntry{
		ID:         strings.TrimSpace(timelineID),
		Type:       "pod_attachment_added",
		Summary:    "Proof-of-delivery attachment uploaded",
		OccurredAt: now.UTC(),
		Metadata: map[string]string{
			"attachment_id":   attachment.ID,
			"attachment_kind": attachment.Kind,
		},
	})
	return updated, nil
}

func (j Job) AddNote(note JobNote, now time.Time, timelineID string) (Job, error) {
	if strings.TrimSpace(note.ID) == "" {
		return Job{}, errors.New("note id is required")
	}
	if strings.TrimSpace(note.Text) == "" {
		return Job{}, errors.New("note text is required")
	}

	updated := j
	note.ID = strings.TrimSpace(note.ID)
	note.Text = strings.TrimSpace(note.Text)
	note.AuthorID = strings.TrimSpace(note.AuthorID)
	note.CreatedAt = now.UTC()
	updated.Notes = append(updated.Notes, note)
	updated.UpdatedAt = now.UTC()
	updated.appendTimeline(JobTimelineEntry{
		ID:         strings.TrimSpace(timelineID),
		Type:       "job_note_added",
		Summary:    "Dispatcher note added to job",
		OccurredAt: now.UTC(),
		Metadata: map[string]string{
			"note_id": note.ID,
		},
	})
	return updated, nil
}

func (j Job) AddAttachment(attachment JobAttachment, now time.Time, timelineID string) (Job, error) {
	if strings.TrimSpace(attachment.ID) == "" || strings.TrimSpace(attachment.Name) == "" {
		return Job{}, errors.New("attachment id and name are required")
	}
	updated := j
	attachment.UploadedAt = now.UTC()
	updated.Attachments = append(append([]JobAttachment{}, j.Attachments...), attachment)
	updated.UpdatedAt = now.UTC()
	updated.appendTimeline(JobTimelineEntry{
		ID:         strings.TrimSpace(timelineID),
		Type:       "job_attachment_added",
		Summary:    "Attachment added to job",
		OccurredAt: now.UTC(),
		Metadata:   map[string]string{"attachment_id": attachment.ID, "name": attachment.Name},
	})
	return updated, nil
}
