package domain

import (
	"errors"
	"math"
	"strings"
	"time"
)

type SettlementStatus string

const (
	SettlementStatusPending SettlementStatus = "pending"
	SettlementStatusPaid    SettlementStatus = "paid"
)

type Settlement struct {
	ID                 string
	AggregatorTenantID string
	OperatorTenantID   string
	RelationshipID     string
	PeriodStart        time.Time
	PeriodEnd          time.Time
	GrossEarningsNgn   float64
	// The fee rate when this was calculated, so the figure stays explainable after the rate changes.
	FeeRatePctApplied float64
	AggregatorFeeNgn  float64
	NetPayoutNgn      float64
	Status            SettlementStatus
	PaymentReference  string
	PaidAt            *time.Time
	PaidBy            string
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// Rounded to the kobo: Naira has no smaller unit.
func NewSettlement(params Settlement) (Settlement, error) {
	if strings.TrimSpace(params.ID) == "" {
		return Settlement{}, errors.New("settlement id is required")
	}
	if strings.TrimSpace(params.AggregatorTenantID) == "" {
		return Settlement{}, errors.New("aggregator tenant id is required")
	}
	if strings.TrimSpace(params.OperatorTenantID) == "" {
		return Settlement{}, errors.New("operator tenant id is required")
	}
	if strings.TrimSpace(params.RelationshipID) == "" {
		return Settlement{}, errors.New("relationship id is required")
	}
	if params.PeriodStart.IsZero() || params.PeriodEnd.IsZero() {
		return Settlement{}, errors.New("period start and end are required")
	}
	if !params.PeriodStart.Before(params.PeriodEnd) {
		return Settlement{}, errors.New("period start must be before period end")
	}
	if params.GrossEarningsNgn < 0 {
		return Settlement{}, errors.New("gross earnings cannot be negative")
	}
	if params.FeeRatePctApplied < 0 || params.FeeRatePctApplied > 100 {
		return Settlement{}, errors.New("fee rate must be between 0 and 100")
	}
	if params.CreatedAt.IsZero() || params.UpdatedAt.IsZero() {
		return Settlement{}, errors.New("created_at and updated_at are required")
	}

	fee := roundToKobo(params.GrossEarningsNgn * params.FeeRatePctApplied / 100)
	net := roundToKobo(params.GrossEarningsNgn - fee)

	return Settlement{
		ID:                 strings.TrimSpace(params.ID),
		AggregatorTenantID: strings.TrimSpace(params.AggregatorTenantID),
		OperatorTenantID:   strings.TrimSpace(params.OperatorTenantID),
		RelationshipID:     strings.TrimSpace(params.RelationshipID),
		PeriodStart:        params.PeriodStart.UTC(),
		PeriodEnd:          params.PeriodEnd.UTC(),
		GrossEarningsNgn:   params.GrossEarningsNgn,
		FeeRatePctApplied:  params.FeeRatePctApplied,
		AggregatorFeeNgn:   fee,
		NetPayoutNgn:       net,
		Status:             SettlementStatusPending,
		CreatedAt:          params.CreatedAt.UTC(),
		UpdatedAt:          params.UpdatedAt.UTC(),
	}, nil
}

func roundToKobo(value float64) float64 {
	return math.Round(value*100) / 100
}

func (s Settlement) Pay(paymentReference, paidBy string, now time.Time) (Settlement, error) {
	paymentReference = strings.TrimSpace(paymentReference)
	if paymentReference == "" {
		return Settlement{}, errors.New("a payment reference is required")
	}
	if s.Status == SettlementStatusPaid {
		return Settlement{}, errors.New("this settlement has already been paid")
	}

	updated := s
	updated.Status = SettlementStatusPaid
	updated.PaymentReference = paymentReference
	updated.PaidBy = strings.TrimSpace(paidBy)
	paidAt := now.UTC()
	updated.PaidAt = &paidAt
	updated.UpdatedAt = paidAt
	return updated, nil
}
