package dispatchhttp

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/truckmoov/services-go/pkg/activitylog"
	httpx "github.com/truckmoov/services-go/pkg/http"
)

func allowMethods(w http.ResponseWriter, r *http.Request, methods ...string) bool {
	if slices.Contains(methods, r.Method) {
		return true
	}
	httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
	return false
}

func decodeJSONBody(r *http.Request, dest any) error {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	return decoder.Decode(dest)
}

func decodeRequest[T any](w http.ResponseWriter, r *http.Request) (T, bool) {
	var req T
	if err := decodeJSONBody(r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid request body")
		return req, false
	}
	return req, true
}

func requireTenantID(w http.ResponseWriter, r *http.Request) (string, bool) {
	tenantID := strings.TrimSpace(httpx.TenantIDFromRequest(r))
	if tenantID == "" {
		httpx.WriteError(w, http.StatusUnauthorized, "authenticated tenant context is required")
		return "", false
	}
	return tenantID, true
}

func rejectClientTenantQuery(w http.ResponseWriter, r *http.Request) bool {
	query := r.URL.Query()
	for _, key := range []string{"tenant_id", "tenantId"} {
		if _, ok := query[key]; ok {
			httpx.WriteError(w, http.StatusBadRequest, key+" must not be supplied; tenant context is derived from the access token")
			return true
		}
	}
	return false
}

// requireDispatcher admits only the roles that run dispatch, answering 401 or 403 otherwise.
func requireDispatcher(w http.ResponseWriter, r *http.Request) (string, bool) {
	claims, ok := httpx.ClaimsFromRequest(r)
	if !ok || claims == nil || strings.TrimSpace(claims.TenantID) == "" {
		httpx.WriteError(w, http.StatusUnauthorized, http.StatusText(http.StatusUnauthorized))
		return "", false
	}
	if !isDispatcherRole(claims.Role) {
		httpx.WriteError(w, http.StatusForbidden, http.StatusText(http.StatusForbidden))
		return "", false
	}
	return strings.TrimSpace(claims.TenantID), true
}

func isDispatcherRole(role string) bool {
	switch strings.ToUpper(strings.TrimSpace(role)) {
	case "DISPATCHER", "OPERATIONS_MANAGER", "ENTERPRISE_ADMIN", "PLATFORM_ADMIN":
		return true
	default:
		return false
	}
}

func requestSubject(r *http.Request) string {
	claims, ok := httpx.ClaimsFromRequest(r)
	if !ok {
		return ""
	}
	return strings.TrimSpace(claims.Subject)
}

func requestActor(r *http.Request) string {
	claims, ok := httpx.ClaimsFromRequest(r)
	if !ok || claims == nil {
		return ""
	}
	return firstNonEmpty(claims.Subject, claims.Email)
}

// pathID reads {id} from prefix + "{id}/" + action.
func pathID(path, prefix, action string) (string, bool) {
	parts := strings.Split(strings.Trim(strings.TrimPrefix(path, prefix), "/"), "/")
	if len(parts) != 2 || parts[1] != action {
		return "", false
	}
	return parts[0], true
}

func (h *Handler) publishJobActivity(r *http.Request, tenantID, jobID, action, summary string, metadata map[string]any) {
	h.publishActivity(r, activitylog.PublishCommand{
		TenantID:   tenantID,
		Service:    "dispatch",
		Action:     action,
		EntityType: "job",
		EntityID:   jobID,
		Summary:    summary,
		Metadata:   metadata,
	})
}

// publishActivity is best effort: the request already succeeded.
func (h *Handler) publishActivity(r *http.Request, command activitylog.PublishCommand) {
	if h.activityPublisher == nil {
		return
	}
	if claims, ok := httpx.ClaimsFromRequest(r); ok && claims != nil {
		if command.ActorID == "" {
			command.ActorID = firstNonEmpty(claims.Subject, claims.Email)
		}
		if command.ActorRole == "" {
			command.ActorRole = strings.TrimSpace(claims.Role)
		}
	}
	if command.OccurredAt.IsZero() {
		command.OccurredAt = time.Now().UTC()
	}
	if err := h.activityPublisher.Publish(r.Context(), command); err != nil {
		slog.WarnContext(r.Context(), "activity_publish_failed", "action", command.Action, "entity_id", command.EntityID, "error", err)
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func nonEmpty(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

// parseTimeValue also accepts an HTML datetime-local value, which has no zone, read in local time.
func parseTimeValue(value *string) (*time.Time, error) {
	if value == nil {
		return nil, nil
	}
	trimmed := strings.TrimSpace(*value)
	if trimmed == "" {
		return nil, nil
	}
	parsed, err := time.Parse(time.RFC3339, trimmed)
	if err != nil {
		parsed, err = time.ParseInLocation("2006-01-02T15:04", trimmed, time.Local)
		if err != nil {
			return nil, err
		}
	}
	parsedUTC := parsed.UTC()
	return &parsedUTC, nil
}

func parseOptionalTime(raw string) (*time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// The lenient parsers below treat a malformed filter as no filter.

func parseOptionalFloat(raw string) *float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil {
		return nil
	}
	return &v
}

func parseOptionalInstant(raw string) *time.Time {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(raw))
	if err != nil {
		return nil
	}
	return &t
}

func parseOptionalDate(raw string) *time.Time {
	raw = strings.TrimSpace(raw)
	if t, err := time.Parse("2006-01-02", raw); err == nil {
		return &t
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
		return &day
	}
	return nil
}

func parsePositiveIntOrZero(value string) int {
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed < 0 {
		return 0
	}
	return parsed
}
