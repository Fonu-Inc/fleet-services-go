package notificationhttp

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/truckmoov/services-go/internal/notification/application"
	"github.com/truckmoov/services-go/internal/notification/domain"
	httpx "github.com/truckmoov/services-go/pkg/http"
)

func parsePositiveInt(raw string) int {
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || value < 0 {
		return 0
	}
	return value
}

func respond(w http.ResponseWriter, status int, body any, err error) {
	if err != nil {
		respondError(w, err)
		return
	}
	httpx.WriteOK(w, status, body)
}

func decodeJSON(w http.ResponseWriter, r *http.Request, into any) bool {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid request body")
		return false
	}
	return true
}

func respondError(w http.ResponseWriter, err error) {
	var input application.InboxInputError
	switch {
	case isNotFound(err):
		httpx.WriteError(w, http.StatusNotFound, "not found")
	case errors.Is(err, application.ErrInvalidInboxCursor):
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
	case errors.As(err, &input):
		httpx.WriteError(w, http.StatusBadRequest, input.Error())
	case errors.Is(err, application.ErrWhatsAppConversationLocked):
		httpx.WriteError(w, http.StatusConflict, "The 24-hour window has closed. Send an approved template to reopen it.", application.ErrorCodeWindowLocked)
	case errors.Is(err, application.ErrSMSTemplateNameTaken), errors.Is(err, application.ErrCannedReplyShortcutTaken), errors.Is(err, application.ErrCampaignAlreadyRunning):
		httpx.WriteError(w, http.StatusConflict, err.Error())
	case errors.Is(err, application.ErrOutreachPhoneInvalid):
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, application.ErrVoiceNotConfigured):
		httpx.WriteError(w, http.StatusServiceUnavailable, err.Error())
	default:
		respondUpstream(w, err)
	}
}

func isNotFound(err error) bool {
	for _, missing := range []error{
		application.ErrWhatsAppConversationNotFound,
		application.ErrPlatformMediaNotFound,
		application.ErrCannedReplyNotFound,
		application.ErrCampaignNotFound,
		application.ErrSMSTemplateNotFound,
		application.ErrVoicePromptNotFound,
		application.ErrVoiceCallNotFound,
	} {
		if errors.Is(err, missing) {
			return true
		}
	}
	return false
}

func respondUpstream(w http.ResponseWriter, err error) {
	if _, isMeta := domain.AsWhatsAppAPIError(err); isMeta {
		httpx.WriteError(w, http.StatusBadGateway, domain.PlainErrorText(err))
		return
	}
	httpx.WriteError(w, http.StatusBadGateway, "could not complete the request")
}

func decodeLenientJSON(w http.ResponseWriter, r *http.Request, target any) bool {
	payload, err := io.ReadAll(r.Body)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid request body")
		return false
	}
	if err := json.Unmarshal(payload, target); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid request body")
		return false
	}
	return true
}
