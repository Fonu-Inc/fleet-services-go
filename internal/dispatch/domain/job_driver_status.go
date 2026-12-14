package domain

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

type DriverStatusRequestState string

const (
	DriverStatusRequestPending   DriverStatusRequestState = "pending"
	DriverStatusRequestConfirmed DriverStatusRequestState = "confirmed"
)

type DriverStatusRequest struct {
	ID              string                   `json:"id"`
	RequestedStatus JobStatus                `json:"requested_status"`
	Keyword         string                   `json:"keyword"`
	Channel         string                   `json:"channel"`
	DriverID        string                   `json:"driver_id"`
	DriverPhone     string                   `json:"driver_phone,omitempty"`
	RawMessage      string                   `json:"raw_message,omitempty"`
	SourceMessageID string                   `json:"source_message_id,omitempty"`
	State           DriverStatusRequestState `json:"state"`
	RequestedAt     time.Time                `json:"requested_at"`
	ConfirmedAt     *time.Time               `json:"confirmed_at,omitempty"`
	ConfirmedBy     string                   `json:"confirmed_by,omitempty"`
}

func (j Job) ReportDriverStatusRequest(requestedStatus JobStatus, driverID, driverPhone, keyword, rawMessage, sourceMessageID, channel string, now time.Time, requestID, timelineID string) (Job, DriverStatusRequest, error) {
	if strings.TrimSpace(driverID) == "" {
		return Job{}, DriverStatusRequest{}, errors.New("driver id is required")
	}
	if strings.TrimSpace(keyword) == "" {
		return Job{}, DriverStatusRequest{}, errors.New("driver keyword is required")
	}
	if strings.TrimSpace(channel) == "" {
		return Job{}, DriverStatusRequest{}, errors.New("channel is required")
	}
	if strings.TrimSpace(requestID) == "" {
		return Job{}, DriverStatusRequest{}, errors.New("driver status request id is required")
	}
	if j.Status == StatusCancelled || j.Status == StatusDelivered {
		return Job{}, DriverStatusRequest{}, errors.New("driver status reports are not allowed for the current job status")
	}
	if j.AssignedDriverID == "" {
		return Job{}, DriverStatusRequest{}, errors.New("job has no assigned driver")
	}
	if strings.TrimSpace(driverID) != strings.TrimSpace(j.AssignedDriverID) {
		return Job{}, DriverStatusRequest{}, errors.New("driver status report must come from the assigned driver")
	}
	if strings.TrimSpace(j.AssignedDriverPhone) != "" && strings.TrimSpace(driverPhone) != "" && normalizeDispatchPhone(driverPhone) != normalizeDispatchPhone(j.AssignedDriverPhone) {
		return Job{}, DriverStatusRequest{}, errors.New("driver status report must come from the assigned driver's stored phone number")
	}
	if !isDriverReportedStatus(requestedStatus) {
		return Job{}, DriverStatusRequest{}, fmt.Errorf("unsupported driver reported status %q", requestedStatus)
	}

	expectedStatus, ok := NextDriverReportedStatus(j.Status)
	if !ok {
		return Job{}, DriverStatusRequest{}, errors.New("driver status reports are not allowed for the current job status")
	}
	if requestedStatus != expectedStatus {
		return Job{}, DriverStatusRequest{}, fmt.Errorf("driver can only report next status %q", expectedStatus)
	}

	for _, existing := range j.DriverStatusRequests {
		if existing.State != DriverStatusRequestPending {
			continue
		}
		if strings.TrimSpace(sourceMessageID) != "" && strings.TrimSpace(existing.SourceMessageID) == strings.TrimSpace(sourceMessageID) {
			return Job{}, DriverStatusRequest{}, errors.New("driver status report for this message has already been recorded")
		}
		if existing.RequestedStatus == requestedStatus {
			return Job{}, DriverStatusRequest{}, errors.New("a pending driver status request already exists for this status")
		}
	}

	requestedAt := now.UTC()
	request := DriverStatusRequest{
		ID:              strings.TrimSpace(requestID),
		RequestedStatus: requestedStatus,
		Keyword:         strings.TrimSpace(keyword),
		Channel:         strings.TrimSpace(channel),
		DriverID:        strings.TrimSpace(driverID),
		DriverPhone:     strings.TrimSpace(driverPhone),
		RawMessage:      strings.TrimSpace(rawMessage),
		SourceMessageID: strings.TrimSpace(sourceMessageID),
		State:           DriverStatusRequestPending,
		RequestedAt:     requestedAt,
	}

	updated := j
	updated.DriverStatusRequests = append(updated.DriverStatusRequests, request)
	updated.UpdatedAt = requestedAt
	updated.appendTimeline(JobTimelineEntry{
		ID:         strings.TrimSpace(timelineID),
		Type:       "driver_status_reported",
		Summary:    fmt.Sprintf("Driver reported %s via %s", requestedStatus, strings.TrimSpace(channel)),
		OccurredAt: requestedAt,
		Metadata: map[string]string{
			"request_id":        request.ID,
			"requested_status":  string(request.RequestedStatus),
			"driver_id":         request.DriverID,
			"driver_phone":      request.DriverPhone,
			"keyword":           request.Keyword,
			"channel":           request.Channel,
			"source_message_id": request.SourceMessageID,
		},
	})

	return updated, request, nil
}

func (j Job) ConfirmDriverStatusRequest(requestID, confirmedBy string, now time.Time, confirmationTimelineID, statusTimelineID string) (Job, DriverStatusRequest, error) {
	if strings.TrimSpace(requestID) == "" {
		return Job{}, DriverStatusRequest{}, errors.New("driver status request id is required")
	}

	requestIndex := -1
	for idx, request := range j.DriverStatusRequests {
		if strings.TrimSpace(request.ID) == strings.TrimSpace(requestID) {
			requestIndex = idx
			break
		}
	}
	if requestIndex == -1 {
		return Job{}, DriverStatusRequest{}, ErrDriverStatusRequestNotFound
	}
	if j.DriverStatusRequests[requestIndex].State != DriverStatusRequestPending {
		return Job{}, DriverStatusRequest{}, errors.New("driver status request is not pending")
	}

	request := j.DriverStatusRequests[requestIndex]
	if !isTransitionAllowed(j.Status, request.RequestedStatus) {
		return Job{}, DriverStatusRequest{}, fmt.Errorf("invalid status transition %q -> %q", j.Status, request.RequestedStatus)
	}

	confirmedAt := now.UTC()
	updated := j
	updated.DriverStatusRequests[requestIndex].State = DriverStatusRequestConfirmed
	updated.DriverStatusRequests[requestIndex].ConfirmedBy = strings.TrimSpace(confirmedBy)
	updated.DriverStatusRequests[requestIndex].ConfirmedAt = &confirmedAt
	request = updated.DriverStatusRequests[requestIndex]

	previousStatus := updated.Status
	updated.Status = request.RequestedStatus
	updated.stampDelivered(confirmedAt)
	updated.UpdatedAt = confirmedAt
	updated.appendTimeline(JobTimelineEntry{
		ID:         strings.TrimSpace(confirmationTimelineID),
		Type:       "driver_status_confirmed",
		Summary:    "Dispatcher confirmed driver reported status",
		OccurredAt: confirmedAt,
		Metadata: map[string]string{
			"request_id":       request.ID,
			"requested_status": string(request.RequestedStatus),
			"driver_id":        request.DriverID,
			"confirmed_by":     strings.TrimSpace(confirmedBy),
		},
	})
	updated.appendTimeline(JobTimelineEntry{
		ID:         strings.TrimSpace(statusTimelineID),
		Type:       "job_status_updated",
		Summary:    "Job status updated",
		OccurredAt: confirmedAt,
		Metadata: map[string]string{
			"from_status":  string(previousStatus),
			"to_status":    string(request.RequestedStatus),
			"request_id":   request.ID,
			"source":       "driver_status_confirmation",
			"confirmed_by": strings.TrimSpace(confirmedBy),
		},
	})

	return updated, request, nil
}

func normalizeDispatchPhone(value string) string {
	normalized := strings.TrimSpace(value)
	normalized = strings.TrimPrefix(normalized, "whatsapp:")
	replacer := strings.NewReplacer(" ", "", "-", "", "(", "", ")", "")
	normalized = replacer.Replace(normalized)
	return strings.TrimPrefix(normalized, "+")
}
