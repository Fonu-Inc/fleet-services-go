package dispatchhttp

import (
	"context"
	"net/http"
	"strings"

	"github.com/truckmoov/services-go/internal/dispatch/application"
	"github.com/truckmoov/services-go/internal/dispatch/domain"
	httpx "github.com/truckmoov/services-go/pkg/http"
)

type addOperatorRequest struct {
	OperatorTenantID string   `json:"operator_tenant_id,omitempty"`
	InvitedEmail     string   `json:"invited_email,omitempty"`
	Types            []string `json:"types"`
	FeeRatePct       float64  `json:"fee_rate_pct"`
	Regions          []string `json:"regions,omitempty"`
}

type removeOperatorRequest struct {
	Reason string `json:"reason"`
}

type assignSubDispatchJobRequest struct {
	OperatorTenantID string  `json:"operator_tenant_id"`
	OfferedRateNgn   float64 `json:"offered_rate_ngn"`
}

type rateOperatorRequest struct {
	OperatorTenantID string `json:"operator_tenant_id"`
	JobID            string `json:"job_id"`
	Value            int    `json:"value"`
	Note             string `json:"note,omitempty"`
}

type paySettlementRequest struct {
	PaymentReference string `json:"payment_reference"`
}

func (h *Handler) requireAggregator(w http.ResponseWriter) bool {
	if h.summaryFiguresUseCase == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "aggregator network is not configured")
		return false
	}
	return true
}

func (h *Handler) aggregatorRead(w http.ResponseWriter, r *http.Request, fetch func(ctx context.Context, tenantID string) (any, error)) {
	if h.requireAggregator(w) {
		serveTenantRead(w, r, fetch)
	}
}

func (h *Handler) aggregatorSummary(w http.ResponseWriter, r *http.Request) {
	h.aggregatorRead(w, r, func(ctx context.Context, tenantID string) (any, error) {
		return h.summaryFiguresUseCase.Execute(ctx, tenantID)
	})
}

func (h *Handler) aggregatorSubDispatchQueue(w http.ResponseWriter, r *http.Request) {
	h.aggregatorRead(w, r, func(ctx context.Context, tenantID string) (any, error) {
		return h.subDispatchQueueUseCase.Execute(ctx, tenantID)
	})
}

func (h *Handler) aggregatorPerformance(w http.ResponseWriter, r *http.Request) {
	h.aggregatorRead(w, r, func(ctx context.Context, tenantID string) (any, error) {
		return h.operatorPerformanceUseCase.Execute(ctx, tenantID)
	})
}

func (h *Handler) aggregatorComplianceSnapshot(w http.ResponseWriter, r *http.Request) {
	h.aggregatorRead(w, r, func(ctx context.Context, tenantID string) (any, error) {
		return h.complianceSnapshotUseCase.Execute(ctx, tenantID)
	})
}

func (h *Handler) aggregatorTopOperators(w http.ResponseWriter, r *http.Request) {
	h.aggregatorRead(w, r, func(ctx context.Context, tenantID string) (any, error) {
		return h.topPerformingOperatorsUseCase.Execute(ctx, tenantID)
	})
}

func (h *Handler) aggregatorActivity(w http.ResponseWriter, r *http.Request) {
	h.aggregatorRead(w, r, func(ctx context.Context, tenantID string) (any, error) {
		return h.listAggregatorActivityUseCase.Execute(ctx, tenantID)
	})
}

func (h *Handler) aggregatorSettlements(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	h.aggregatorRead(w, r, func(ctx context.Context, tenantID string) (any, error) {
		return h.listSettlementsUseCase.Execute(ctx, tenantID, parsePositiveIntOrZero(q.Get("limit")), parsePositiveIntOrZero(q.Get("offset")))
	})
}

func (h *Handler) aggregatorOperators(w http.ResponseWriter, r *http.Request) {
	if !h.requireAggregator(w) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		serveTenantRead(w, r, h.listLinkedOperatorsUseCase.Execute)
	case http.MethodPost:
		h.addOperator(w, r)
	default:
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) addOperator(w http.ResponseWriter, r *http.Request) {
	req, ok := decodeRequest[addOperatorRequest](w, r)
	if !ok {
		return
	}
	tenantID, ok := requireTenantID(w, r)
	if !ok {
		return
	}
	relationship, err := h.addOperatorUseCase.Execute(r.Context(), application.AddOperatorCommand{
		AggregatorTenantID: tenantID,
		OperatorTenantID:   strings.TrimSpace(req.OperatorTenantID),
		InvitedEmail:       strings.TrimSpace(req.InvitedEmail),
		Types:              trimmedAs[domain.RelationshipType](req.Types),
		FeeRatePct:         req.FeeRatePct,
		Regions:            trimmedAs[domain.Region](req.Regions),
	})
	if err != nil {
		writeBadRequestError(w, err)
		return
	}
	httpx.WriteOK(w, http.StatusCreated, relationship)
}

// removeOperator handles /dispatch/aggregator/operators/{id}/remove.
func (h *Handler) removeOperator(w http.ResponseWriter, r *http.Request) {
	if !h.requireAggregator(w) || !allowMethods(w, r, http.MethodPost) {
		return
	}
	tenantID, ok := requireTenantID(w, r)
	if !ok {
		return
	}
	relationshipID, ok := pathID(r.URL.Path, "/dispatch/aggregator/operators/", "remove")
	if !ok {
		httpx.WriteError(w, http.StatusNotFound, "not found")
		return
	}
	req, ok := decodeRequest[removeOperatorRequest](w, r)
	if !ok {
		return
	}
	relationship, err := h.removeOperatorUseCase.Execute(r.Context(), application.RemoveOperatorCommand{
		AggregatorTenantID: tenantID,
		RelationshipID:     relationshipID,
		Reason:             req.Reason,
	})
	if err != nil {
		writeBadRequestError(w, err)
		return
	}
	httpx.WriteOK(w, http.StatusOK, relationship)
}

// acceptAggregatorInvite handles /dispatch/aggregator/invites/{id}/accept.
func (h *Handler) acceptAggregatorInvite(w http.ResponseWriter, r *http.Request) {
	if !h.requireAggregator(w) || !allowMethods(w, r, http.MethodPost) {
		return
	}
	relationshipID, ok := pathID(r.URL.Path, "/dispatch/aggregator/invites/", "accept")
	if !ok {
		httpx.WriteError(w, http.StatusNotFound, "not found")
		return
	}
	claims, ok := httpx.ClaimsFromRequest(r)
	if !ok || claims == nil || strings.TrimSpace(claims.TenantID) == "" {
		httpx.WriteError(w, http.StatusUnauthorized, "authenticated tenant context is required")
		return
	}
	relationship, err := h.acceptAggregatorInviteUseCase.Execute(r.Context(), application.AcceptAggregatorInviteCommand{
		RelationshipID:        relationshipID,
		AcceptingTenantID:     claims.TenantID,
		AcceptingAccountEmail: claims.Email,
	})
	if err != nil {
		writeBadRequestError(w, err)
		return
	}
	httpx.WriteOK(w, http.StatusOK, relationship)
}

// assignSubDispatchJob handles /dispatch/aggregator/sub-dispatch/{jobId}/assign.
func (h *Handler) assignSubDispatchJob(w http.ResponseWriter, r *http.Request) {
	if !h.requireAggregator(w) || !allowMethods(w, r, http.MethodPost) {
		return
	}
	tenantID, ok := requireTenantID(w, r)
	if !ok {
		return
	}
	jobID, ok := pathID(r.URL.Path, "/dispatch/aggregator/sub-dispatch/", "assign")
	if !ok {
		httpx.WriteError(w, http.StatusNotFound, "not found")
		return
	}
	req, ok := decodeRequest[assignSubDispatchJobRequest](w, r)
	if !ok {
		return
	}
	offer, err := h.assignSubDispatchJobUseCase.Execute(r.Context(), application.AssignSubDispatchJobCommand{
		AggregatorTenantID: tenantID,
		JobID:              jobID,
		OperatorTenantID:   strings.TrimSpace(req.OperatorTenantID),
		OfferedRateNgn:     req.OfferedRateNgn,
	})
	if err != nil {
		writeBadRequestError(w, err)
		return
	}
	httpx.WriteOK(w, http.StatusCreated, offer)
}

func (h *Handler) rateOperator(w http.ResponseWriter, r *http.Request) {
	if !h.requireAggregator(w) {
		return
	}
	req, tenantID, ok := decodeTenantPost[rateOperatorRequest](w, r)
	if !ok {
		return
	}
	rating, err := h.rateOperatorUseCase.Execute(r.Context(), application.RateOperatorCommand{
		RaterTenantID:    tenantID,
		OperatorTenantID: strings.TrimSpace(req.OperatorTenantID),
		JobID:            strings.TrimSpace(req.JobID),
		Value:            req.Value,
		Note:             req.Note,
	})
	if err != nil {
		writeBadRequestError(w, err)
		return
	}
	httpx.WriteOK(w, http.StatusCreated, rating)
}

// paySettlement handles /dispatch/aggregator/settlements/{id}/pay.
func (h *Handler) paySettlement(w http.ResponseWriter, r *http.Request) {
	if !h.requireAggregator(w) || !allowMethods(w, r, http.MethodPost) {
		return
	}
	settlementID, ok := pathID(r.URL.Path, "/dispatch/aggregator/settlements/", "pay")
	if !ok {
		httpx.WriteError(w, http.StatusNotFound, "not found")
		return
	}
	req, ok := decodeRequest[paySettlementRequest](w, r)
	if !ok {
		return
	}
	tenantID, ok := requireTenantID(w, r)
	if !ok {
		return
	}
	settlement, err := h.paySettlementUseCase.Execute(r.Context(), application.PaySettlementCommand{
		AggregatorTenantID: tenantID,
		SettlementID:       settlementID,
		PaymentReference:   strings.TrimSpace(req.PaymentReference),
		PaidBy:             requestActor(r),
	})
	if err != nil {
		writeBadRequestError(w, err)
		return
	}
	httpx.WriteOK(w, http.StatusOK, settlement)
}

func trimmedAs[T ~string](values []string) []T {
	converted := make([]T, 0, len(values))
	for _, v := range values {
		converted = append(converted, T(strings.TrimSpace(v)))
	}
	return converted
}
