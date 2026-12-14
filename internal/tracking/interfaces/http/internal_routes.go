package trackinghttp

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/truckmoov/services-go/internal/tracking/application"
	httpx "github.com/truckmoov/services-go/pkg/http"
)

var quarantineActionStatus = map[string]string{
	"dismiss": application.QuarantineDismissed,
	"block":   application.QuarantineBlocked,
	"unblock": application.QuarantineActive,
}

// authServiceOnly hides these routes as not found from every caller but auth.
func authServiceOnly(w http.ResponseWriter, r *http.Request, method string) bool {
	if !allowMethod(w, r, method) {
		return false
	}
	claims, ok := httpx.ClaimsFromRequest(r)
	if !ok || claims == nil || claims.Service != "auth" {
		httpx.NotFound(w, r)
		return false
	}
	return true
}

func (h *Handler) blockedDevices(w http.ResponseWriter, r *http.Request) {
	if authServiceOnly(w, r, http.MethodGet) {
		httpx.WriteOK(w, http.StatusOK, h.gate.BlockedDevices())
	}
}

func (h *Handler) messagesHourly(w http.ResponseWriter, r *http.Request) {
	if authServiceOnly(w, r, http.MethodGet) {
		httpx.WriteOK(w, http.StatusOK, h.rate.Report(time.Now()))
	}
}

func (h *Handler) quarantineList(w http.ResponseWriter, r *http.Request) {
	if !authServiceOnly(w, r, http.MethodGet) {
		return
	}
	devices, err := h.quarantine.List(r.Context())
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "quarantine list unavailable")
		return
	}
	httpx.WriteOK(w, http.StatusOK, map[string]any{"devices": devices})
}

func (h *Handler) quarantineAction(w http.ResponseWriter, r *http.Request) {
	if !authServiceOnly(w, r, http.MethodPost) {
		return
	}
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/tracking/internal/quarantine/"), "/"), "/")
	if len(parts) != 2 || parts[0] == "" {
		httpx.NotFound(w, r)
		return
	}
	imei, action := parts[0], parts[1]
	var err error
	switch action {
	case "dismiss":
		err = h.quarantine.Dismiss(r.Context(), imei)
	case "block":
		err = h.quarantine.Block(r.Context(), imei)
	case "unblock":
		err = h.quarantine.Unblock(r.Context(), imei)
	default:
		httpx.NotFound(w, r)
		return
	}
	switch {
	case errors.Is(err, application.ErrQuarantineNotFound):
		httpx.WriteError(w, http.StatusNotFound, "unrecognised device not found")
	case errors.Is(err, application.ErrQuarantineBlocked):
		httpx.WriteError(w, http.StatusConflict, "IMEI is blocked: unblock it first")
	case errors.Is(err, application.ErrQuarantineNotBlocked):
		httpx.WriteError(w, http.StatusConflict, "IMEI is not blocked")
	case err != nil:
		httpx.WriteError(w, http.StatusInternalServerError, "could not update the unrecognised device")
	default:
		httpx.WriteOK(w, http.StatusOK, map[string]any{"imei": imei, "status": quarantineActionStatus[action]})
	}
}
