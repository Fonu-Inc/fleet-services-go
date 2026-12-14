package trackinghttp

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/truckmoov/services-go/internal/tracking/application"
	httpx "github.com/truckmoov/services-go/pkg/http"
)

func (h *Handler) ingest(w http.ResponseWriter, r *http.Request) {
	if !allowMethod(w, r, http.MethodPost) {
		return
	}
	h.ingestWithAdapter(w, r, genericAdapter{})
}

func (h *Handler) ingestVendor(w http.ResponseWriter, r *http.Request) {
	if !allowMethod(w, r, http.MethodPost) {
		return
	}
	vendor := strings.TrimPrefix(r.URL.Path, "/tracking/ingest/vendor/")
	adapter, ok := resolveAdapter(vendor)
	if !ok {
		httpx.WriteError(w, http.StatusBadRequest, "unknown vendor: "+vendor)
		return
	}
	h.ingestWithAdapter(w, r, adapter)
}

func (h *Handler) ingestWithAdapter(w http.ResponseWriter, r *http.Request, adapter vendorAdapter) {
	cmd, err := adapter.decode(r)
	if err == nil && strings.TrimSpace(cmd.IMEI) == "" {
		err = errIMEIRequired
	}
	if errors.Is(err, errIMEIRequired) {
		h.imeiMissing(w, r)
		return
	}
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	result, err := h.ingestLocationUseCase.Execute(r.Context(), cmd)
	switch {
	case errors.Is(err, application.ErrWarmingUp):
		httpx.WriteError(w, http.StatusServiceUnavailable, "warming up, retry")
	case errors.Is(err, application.ErrIdentityUnavailable):
		httpx.WriteError(w, http.StatusServiceUnavailable, "device lookup unavailable, retry")
	case errors.Is(err, application.ErrIngestUnavailable):
		httpx.WriteError(w, http.StatusServiceUnavailable, "location storage unavailable, retry")
	case err != nil:
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
	default:
		httpx.WriteOK(w, http.StatusAccepted, result)
	}
}

func (h *Handler) imeiMissing(w http.ResponseWriter, r *http.Request) {
	total := h.missingIMEI.Add(1)
	if total == 1 || total%100 == 0 {
		slog.Warn("ingest_imei_missing", "total", total, "path", r.URL.Path, "user_agent", r.UserAgent())
	}
	httpx.WriteError(w, http.StatusBadRequest, "imei is required", "imei: this field is required and must not be empty")
}
