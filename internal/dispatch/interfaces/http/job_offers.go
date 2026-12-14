package dispatchhttp

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/truckmoov/services-go/internal/dispatch/application"
	httpx "github.com/truckmoov/services-go/pkg/http"
)

type createJobOfferRequest struct {
	JobID          string  `json:"job_id"`
	TargetTenantID string  `json:"target_tenant_id"`
	OfferedRateNgn float64 `json:"offered_rate_ngn"`
	ExpiresAt      string  `json:"expires_at"`
}

type respondToJobOfferRequest struct {
	Note string `json:"note,omitempty"`
}

func writeJobOffersUnconfigured(w http.ResponseWriter) {
	httpx.WriteError(w, http.StatusServiceUnavailable, "job offers are not configured")
}

// serveTenantRead answers a GET with fetch's result for the caller's tenant, or 502 when it fails.
func serveTenantRead[T any](w http.ResponseWriter, r *http.Request, fetch func(ctx context.Context, tenantID string) (T, error)) {
	if !allowMethods(w, r, http.MethodGet) {
		return
	}
	tenantID, ok := requireTenantID(w, r)
	if !ok {
		return
	}
	result, err := fetch(r.Context(), tenantID)
	if err != nil {
		httpx.WriteError(w, http.StatusBadGateway, err.Error())
		return
	}
	httpx.WriteOK(w, http.StatusOK, result)
}

func (h *Handler) jobOffers(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.listJobOffers(w, r)
	case http.MethodPost:
		h.createJobOffer(w, r)
	default:
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) listJobOffers(w http.ResponseWriter, r *http.Request) {
	if h.listJobOffersUseCase == nil {
		writeJobOffersUnconfigured(w)
		return
	}
	tenantID, ok := requireTenantID(w, r)
	if !ok {
		return
	}

	query := r.URL.Query()
	role := strings.TrimSpace(query.Get("role"))
	if role == "" {
		role = "target"
	}
	if role != "target" && role != "offering" {
		httpx.WriteError(w, http.StatusBadRequest, "role must be target or offering")
		return
	}

	result, err := h.listJobOffersUseCase.Execute(r.Context(), application.JobOfferQuery{
		TenantID: tenantID,
		Role:     role,
		Status:   strings.TrimSpace(query.Get("status")),
		Page:     parsePositiveIntOrZero(query.Get("page")),
		Limit:    parsePositiveIntOrZero(query.Get("limit")),
	})
	if err != nil {
		httpx.WriteError(w, http.StatusBadGateway, err.Error())
		return
	}
	httpx.WriteOK(w, http.StatusOK, result)
}

func (h *Handler) createJobOffer(w http.ResponseWriter, r *http.Request) {
	if h.createJobOfferUseCase == nil {
		writeJobOffersUnconfigured(w)
		return
	}
	tenantID, ok := requireTenantID(w, r)
	if !ok {
		return
	}
	req, ok := decodeRequest[createJobOfferRequest](w, r)
	if !ok {
		return
	}
	expiresAt, err := time.Parse(time.RFC3339, strings.TrimSpace(req.ExpiresAt))
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "expires_at must be an RFC3339 timestamp")
		return
	}

	offer, err := h.createJobOfferUseCase.Execute(r.Context(), application.CreateJobOfferCommand{
		OfferingTenantID: tenantID,
		JobID:            strings.TrimSpace(req.JobID),
		TargetTenantID:   strings.TrimSpace(req.TargetTenantID),
		OfferedRateNgn:   req.OfferedRateNgn,
		ExpiresAt:        expiresAt,
	})
	if err != nil {
		writeBadRequestError(w, err)
		return
	}
	httpx.WriteOK(w, http.StatusCreated, offer)
}

// respondToJobOffer handles /dispatch/job-offers/{id}/accept and .../decline.
func (h *Handler) respondToJobOffer(w http.ResponseWriter, r *http.Request) {
	if !allowMethods(w, r, http.MethodPost) {
		return
	}
	tenantID, ok := requireTenantID(w, r)
	if !ok {
		return
	}
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/dispatch/job-offers/"), "/"), "/")
	if len(parts) != 2 {
		httpx.WriteError(w, http.StatusNotFound, "job offer not found")
		return
	}
	offerID, action := parts[0], parts[1]
	req, ok := decodeRequest[respondToJobOfferRequest](w, r)
	if !ok {
		return
	}
	command := application.RespondToJobOfferCommand{OfferID: offerID, TenantID: tenantID, Note: req.Note}

	var (
		result any
		err    error
	)
	switch action {
	case "accept":
		if h.acceptJobOfferUseCase == nil {
			writeJobOffersUnconfigured(w)
			return
		}
		result, err = h.acceptJobOfferUseCase.Execute(r.Context(), command)
	case "decline":
		if h.declineJobOfferUseCase == nil {
			writeJobOffersUnconfigured(w)
			return
		}
		result, err = h.declineJobOfferUseCase.Execute(r.Context(), command)
	default:
		httpx.WriteError(w, http.StatusNotFound, "job offer not found")
		return
	}
	if err != nil {
		writeBadRequestError(w, err)
		return
	}
	httpx.WriteOK(w, http.StatusOK, result)
}

func (h *Handler) jobOfferCapacity(w http.ResponseWriter, r *http.Request) {
	if h.activeJobCapacityUseCase == nil {
		writeJobOffersUnconfigured(w)
		return
	}
	serveTenantRead(w, r, h.activeJobCapacityUseCase.Execute)
}
