package application

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/truckmoov/services-go/internal/dispatch/domain"
)

func (u *JobLifecycleUseCase) GetJob(_ context.Context, tenantID, jobID string) (domain.Job, error) {
	return u.findJobForTenant(tenantID, jobID)
}

func (u *JobLifecycleUseCase) ListJobs(_ context.Context, tenantID string, filter ListJobsFilter) ([]domain.Job, error) {
	statusMatcher, err := buildJobStatusMatcher(filter.Status)
	if err != nil {
		return nil, err
	}

	var tenantJobs []domain.Job
	if finder, ok := u.repository.(jobStatusFinder); ok && statusMatcher != nil {
		tenantJobs, err = finder.FindByTenantStatuses(u.resolveTenant(tenantID), matchingJobStatuses(statusMatcher))
	} else {
		tenantJobs, err = u.repository.FindByTenant(u.resolveTenant(tenantID))
	}
	if err != nil {
		return nil, fmt.Errorf("list jobs: %w", err)
	}
	jobs := append([]domain.Job{}, tenantJobs...)

	query := strings.ToLower(strings.TrimSpace(filter.Query))
	driverID := strings.TrimSpace(filter.DriverID)
	vehicleID := strings.TrimSpace(filter.VehicleID)

	filtered := make([]domain.Job, 0, len(jobs))
	for _, job := range jobs {
		if statusMatcher != nil && !statusMatcher(job.Status) {
			continue
		}
		if driverID != "" && job.AssignedDriverID != driverID {
			continue
		}
		if vehicleID != "" && job.AssignedVehicleID != vehicleID {
			continue
		}
		if query != "" && !jobMatchesQuery(job, query) {
			continue
		}
		if filter.WeightFromKg != nil && job.LoadWeightKg < *filter.WeightFromKg {
			continue
		}
		if filter.WeightToKg != nil && job.LoadWeightKg > *filter.WeightToKg {
			continue
		}
		if filter.AmountFrom != nil && job.AmountNgn < *filter.AmountFrom {
			continue
		}
		if filter.AmountTo != nil && job.AmountNgn > *filter.AmountTo {
			continue
		}
		if filter.Deadline != nil && !jobDeadlineOnDate(job, *filter.Deadline) {
			continue
		}
		if filter.CreatedFrom != nil && job.CreatedAt.Before(*filter.CreatedFrom) {
			continue
		}
		if filter.CreatedTo != nil && !job.CreatedAt.Before(*filter.CreatedTo) {
			continue
		}
		if !jobDeadlineWithin(job, filter.DeadlineFrom, filter.DeadlineTo) {
			continue
		}
		filtered = append(filtered, job)
	}

	sort.SliceStable(filtered, func(i, j int) bool {
		return filtered[i].CreatedAt.After(filtered[j].CreatedAt)
	})
	return filtered, nil
}

// jobStatusFinder lets a status-filtered list skip loading every other job.
type jobStatusFinder interface {
	FindByTenantStatuses(tenantID string, statuses []domain.JobStatus) ([]domain.Job, error)
}

var allJobStatuses = []domain.JobStatus{
	domain.StatusCreated,
	domain.StatusAssigned,
	domain.StatusEnRoute,
	domain.StatusArrived,
	domain.StatusLoaded,
	domain.StatusDelivered,
	domain.StatusCancelled,
}

func matchingJobStatuses(match func(domain.JobStatus) bool) []domain.JobStatus {
	statuses := make([]domain.JobStatus, 0, len(allJobStatuses))
	for _, status := range allJobStatuses {
		if match(status) {
			statuses = append(statuses, status)
		}
	}
	return statuses
}

// jobDeadlineOnDate reports whether the job's deadline falls on the given
// calendar day (compared in UTC). Jobs without a deadline never match.
func jobDeadlineOnDate(job domain.Job, date time.Time) bool {
	if job.Deadline == nil {
		return false
	}
	d := job.Deadline.UTC()
	return d.Year() == date.Year() && d.Month() == date.Month() && d.Day() == date.Day()
}

// jobDeadlineWithin reports whether the job's deadline lies inside the
// inclusive bounds. With no bounds every job matches; with any bound a job
// without a deadline does not.
func jobDeadlineWithin(job domain.Job, from, to *time.Time) bool {
	if from == nil && to == nil {
		return true
	}
	if job.Deadline == nil {
		return false
	}
	if from != nil && job.Deadline.Before(*from) {
		return false
	}
	if to != nil && job.Deadline.After(*to) {
		return false
	}
	return true
}

type JobStatusSummary struct {
	Total         int            `json:"total"`
	ByStatus      map[string]int `json:"by_status"`
	TotalValueNgn float64        `json:"total_value_ngn"`
}

func (u *JobLifecycleUseCase) SummarizeJobs(ctx context.Context, tenantID string) (JobStatusSummary, error) {
	jobs, err := u.ListJobs(ctx, tenantID, ListJobsFilter{})
	if err != nil {
		return JobStatusSummary{}, err
	}
	byStatus := make(map[string]int, len(allJobStatuses))
	for _, status := range allJobStatuses {
		byStatus[string(status)] = 0
	}
	var totalValueNgn float64
	for _, job := range jobs {
		byStatus[string(job.Status)]++
		if job.Status != domain.StatusCancelled {
			totalValueNgn += job.AmountNgn
		}
	}
	return JobStatusSummary{Total: len(jobs), ByStatus: byStatus, TotalValueNgn: totalValueNgn}, nil
}

func (u *JobLifecycleUseCase) GetTimeline(_ context.Context, tenantID, jobID string) ([]domain.JobTimelineEntry, error) {
	job, err := u.findJobForTenant(tenantID, jobID)
	if err != nil {
		return nil, err
	}

	entries := append([]domain.JobTimelineEntry{}, job.Timeline...)
	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].OccurredAt.Before(entries[j].OccurredAt)
	})

	return entries, nil
}

func buildJobStatusMatcher(raw string) (func(domain.JobStatus) bool, error) {
	status := strings.ToLower(strings.TrimSpace(raw))
	// A comma list matches any of its parts, e.g. "assigned,en-route" for the jobs on the road.
	if strings.Contains(status, ",") {
		var matchers []func(domain.JobStatus) bool
		for _, part := range strings.Split(status, ",") {
			match, err := buildJobStatusMatcher(part)
			if err != nil {
				return nil, err
			}
			if match == nil {
				return nil, nil
			}
			matchers = append(matchers, match)
		}
		return func(current domain.JobStatus) bool {
			for _, match := range matchers {
				if match(current) {
					return true
				}
			}
			return false
		}, nil
	}
	switch status {
	case "", "all":
		return nil, nil
	case "pending":
		return func(current domain.JobStatus) bool { return current == domain.StatusCreated }, nil
	case "in_progress", "in-progress":
		return func(current domain.JobStatus) bool {
			return current == domain.StatusEnRoute ||
				current == domain.StatusArrived ||
				current == domain.StatusLoaded
		}, nil
	case "completed":
		return func(current domain.JobStatus) bool { return current == domain.StatusDelivered }, nil
	default:
		normalized, err := domain.NormalizeStatus(status)
		if err != nil {
			return nil, err
		}
		return func(current domain.JobStatus) bool { return current == normalized }, nil
	}
}

func jobMatchesQuery(job domain.Job, query string) bool {
	for _, field := range []string{
		job.ID,
		job.Reference,
		job.Pickup.Address,
		job.Dropoff.Address,
		job.CargoType,
		job.CargoDescription,
		job.AssignedDriverID,
		job.AssignedVehicleID,
	} {
		if strings.Contains(strings.ToLower(strings.TrimSpace(field)), query) {
			return true
		}
	}
	return false
}
