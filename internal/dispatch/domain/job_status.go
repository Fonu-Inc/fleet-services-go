package domain

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

type JobStatus string

const (
	StatusCreated   JobStatus = "created"
	StatusAssigned  JobStatus = "assigned"
	StatusEnRoute   JobStatus = "en-route"
	StatusArrived   JobStatus = "arrived"
	StatusLoaded    JobStatus = "loaded"
	StatusDelivered JobStatus = "delivered"
	StatusCancelled JobStatus = "cancelled"
)

// workflowNext is the one forward step from each open status; cancel is allowed from any of them.
var workflowNext = map[JobStatus]JobStatus{
	StatusCreated:  StatusAssigned,
	StatusAssigned: StatusEnRoute,
	StatusEnRoute:  StatusArrived,
	StatusArrived:  StatusLoaded,
	StatusLoaded:   StatusDelivered,
}

func NormalizeStatus(value string) (JobStatus, error) {
	status := JobStatus(strings.ToLower(strings.TrimSpace(value)))
	if !isKnownStatus(status) {
		return "", fmt.Errorf("unsupported job status %q", value)
	}
	return status, nil
}

func (j Job) UpdateStatus(status JobStatus, now time.Time, timelineID string) (Job, error) {
	if !isKnownStatus(status) {
		return Job{}, fmt.Errorf("unsupported job status %q", status)
	}
	if status == StatusCancelled {
		return Job{}, errors.New("use cancel action to set cancelled status with reason")
	}
	if !isTransitionAllowed(j.Status, status) {
		return Job{}, fmt.Errorf("invalid status transition %q -> %q", j.Status, status)
	}

	updated := j
	previousStatus := updated.Status
	updated.Status = status
	updated.stampDelivered(now)
	updated.UpdatedAt = now.UTC()
	updated.appendTimeline(JobTimelineEntry{
		ID:         strings.TrimSpace(timelineID),
		Type:       "job_status_updated",
		Summary:    "Job status updated",
		OccurredAt: now.UTC(),
		Metadata: map[string]string{
			"from_status": string(previousStatus),
			"to_status":   string(status),
		},
	})
	return updated, nil
}

// IsActive reports whether the job still needs work done on it. Delivered and
// cancelled jobs are the only terminal states; everything else counts against
// a carrier's active-job cap.
func (j Job) IsActive() bool {
	return j.Status != StatusDelivered && j.Status != StatusCancelled
}

// TimelineDeliveredAt finds when the job reached delivered from its timeline,
// for jobs delivered before DeliveredAt was stamped.
func (j Job) TimelineDeliveredAt() *time.Time {
	for i := len(j.Timeline) - 1; i >= 0; i-- {
		entry := j.Timeline[i]
		if entry.Type != "job_status_updated" && entry.Type != "driver_status_confirmed" {
			continue
		}
		if entry.Metadata["to_status"] == string(StatusDelivered) || entry.Metadata["requested_status"] == string(StatusDelivered) {
			occurredAt := entry.OccurredAt
			return &occurredAt
		}
	}
	return nil
}

// stampDelivered records when the job reached delivered, once, so revenue
// reports can place it in the right month whatever is edited afterwards.
func (j *Job) stampDelivered(now time.Time) {
	if j.Status != StatusDelivered || j.DeliveredAt != nil {
		return
	}
	deliveredAt := now.UTC()
	j.DeliveredAt = &deliveredAt
}

func isKnownStatus(status JobStatus) bool {
	switch status {
	case StatusCreated, StatusAssigned, StatusEnRoute, StatusArrived, StatusLoaded, StatusDelivered, StatusCancelled:
		return true
	default:
		return false
	}
}

func isDriverReportedStatus(status JobStatus) bool {
	switch status {
	case StatusEnRoute, StatusArrived, StatusLoaded, StatusDelivered:
		return true
	default:
		return false
	}
}

func isTransitionAllowed(from, to JobStatus) bool {
	if from == to {
		return true
	}
	next, open := workflowNext[from]
	return open && (to == next || to == StatusCancelled)
}

// NextDriverReportedStatus is the step a driver may report next: none before assignment or after delivery.
func NextDriverReportedStatus(current JobStatus) (JobStatus, bool) {
	if current == StatusCreated {
		return "", false
	}
	next, ok := workflowNext[current]
	return next, ok
}
