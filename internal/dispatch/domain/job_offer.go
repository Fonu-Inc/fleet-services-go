package domain

import (
	"errors"
	"strings"
	"time"
)

// Withdrawn closes the other offers when one carrier accepts; declined would claim the carrier chose not to.
const (
	OfferStatusPending   = "pending"
	OfferStatusAccepted  = "accepted"
	OfferStatusDeclined  = "declined"
	OfferStatusExpired   = "expired"
	OfferStatusWithdrawn = "withdrawn"
)

type JobOffer struct {
	ID    string
	JobID string
	// CarrierJobID differs from JobID only when the carrier already held a job with that id.
	CarrierJobID     string
	OfferingTenantID string
	TargetTenantID   string
	// May differ from the job's own amount (an intermediary's margin); the carrier sees only this.
	OfferedRateNgn float64
	Status         string
	ExpiresAt      time.Time
	ResponseNote   string
	RespondedAt    *time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

func NewJobOffer(params JobOffer) (JobOffer, error) {
	if strings.TrimSpace(params.ID) == "" {
		return JobOffer{}, errors.New("offer id is required")
	}
	if strings.TrimSpace(params.JobID) == "" {
		return JobOffer{}, errors.New("job id is required")
	}
	if strings.TrimSpace(params.OfferingTenantID) == "" {
		return JobOffer{}, errors.New("offering tenant id is required")
	}
	if strings.TrimSpace(params.TargetTenantID) == "" {
		return JobOffer{}, errors.New("target tenant id is required")
	}
	if strings.TrimSpace(params.OfferingTenantID) == strings.TrimSpace(params.TargetTenantID) {
		return JobOffer{}, errors.New("an offer cannot target the tenant that made it")
	}
	if params.OfferedRateNgn <= 0 {
		return JobOffer{}, errors.New("an offered rate is required")
	}
	if params.ExpiresAt.IsZero() {
		return JobOffer{}, errors.New("an expiry is required")
	}

	status := params.Status
	if status == "" {
		status = OfferStatusPending
	}

	return JobOffer{
		ID:               strings.TrimSpace(params.ID),
		JobID:            strings.TrimSpace(params.JobID),
		CarrierJobID:     strings.TrimSpace(params.CarrierJobID),
		OfferingTenantID: strings.TrimSpace(params.OfferingTenantID),
		TargetTenantID:   strings.TrimSpace(params.TargetTenantID),
		OfferedRateNgn:   params.OfferedRateNgn,
		Status:           status,
		ExpiresAt:        params.ExpiresAt.UTC(),
		ResponseNote:     params.ResponseNote,
		RespondedAt:      params.RespondedAt,
		CreatedAt:        params.CreatedAt,
		UpdatedAt:        params.UpdatedAt,
	}, nil
}

func (o JobOffer) CarrierJob() string {
	if o.CarrierJobID != "" {
		return o.CarrierJobID
	}
	return o.JobID
}

// Judged live against now, not a stored flag, so a stale browser copy cannot accept an expired offer.
func (o JobOffer) IsExpired(now time.Time) bool {
	return !o.ExpiresAt.After(now)
}

func (o JobOffer) CanRespond(now time.Time) bool {
	return o.Status == OfferStatusPending && !o.IsExpired(now)
}

func (o JobOffer) Accept(note string, now time.Time) (JobOffer, error) {
	if !o.CanRespond(now) {
		return JobOffer{}, errors.New("this offer can no longer be responded to")
	}
	return o.respond(OfferStatusAccepted, note, now), nil
}

func (o JobOffer) Decline(note string, now time.Time) (JobOffer, error) {
	if !o.CanRespond(now) {
		return JobOffer{}, errors.New("this offer can no longer be responded to")
	}
	return o.respond(OfferStatusDeclined, note, now), nil
}

func (o JobOffer) Withdraw(now time.Time) JobOffer {
	if o.Status != OfferStatusPending {
		return o
	}
	return o.respond(OfferStatusWithdrawn, "Job accepted by another carrier", now)
}

func (o JobOffer) Expire(now time.Time) (JobOffer, error) {
	if o.Status != OfferStatusPending {
		return JobOffer{}, errors.New("only a pending offer expires")
	}
	if !o.IsExpired(now) {
		return JobOffer{}, errors.New("this offer has not expired yet")
	}
	updated := o
	updated.Status = OfferStatusExpired
	updated.UpdatedAt = now.UTC()
	return updated, nil
}

func (o JobOffer) respond(status, note string, now time.Time) JobOffer {
	updated := o
	updated.Status = status
	updated.ResponseNote = strings.TrimSpace(note)
	respondedAt := now.UTC()
	updated.RespondedAt = &respondedAt
	updated.UpdatedAt = respondedAt
	return updated
}
