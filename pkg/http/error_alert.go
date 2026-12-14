package httpx

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/truckmoov/services-go/pkg/alert"
)

const alertStackCapBytes = 4000

type alertRequestKey struct{}

// alertRequest is where inner handlers, which run on copied requests, leave
// the tenant and mux pattern for the alert middleware outside them.
type alertRequest struct {
	mu       sync.Mutex
	tenantID string
	pattern  string
}

func (a *alertRequest) setTenant(tenantID string) {
	a.mu.Lock()
	a.tenantID = tenantID
	a.mu.Unlock()
}

func (a *alertRequest) setPattern(pattern string) {
	if _, route, found := strings.Cut(pattern, " "); found {
		pattern = route
	}
	a.mu.Lock()
	a.pattern = pattern
	a.mu.Unlock()
}

func (a *alertRequest) tenant() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.tenantID
}

func (a *alertRequest) route(path string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.pattern != "" {
		return a.pattern
	}
	return routeTemplate(path)
}

func noteAlertTenant(ctx context.Context, tenantID string) {
	if holder, ok := ctx.Value(alertRequestKey{}).(*alertRequest); ok && tenantID != "" {
		holder.setTenant(tenantID)
	}
}

// AlertRoute wraps the router so the error alert can name the matched mux pattern.
func AlertRoute(mux http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if holder, ok := r.Context().Value(alertRequestKey{}).(*alertRequest); ok {
				holder.setPattern(r.Pattern)
			}
		}()
		mux.ServeHTTP(w, r)
	})
}

// WithErrorAlerts pushes an alert for every 4xx/5xx response and panic, with
// the same tenant's recent requests for context. Wrap it outermost.
func WithErrorAlerts(next http.Handler, notifier *alert.NtfyClient, recent *RecentRequests, serviceName string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		prior := recent.Snapshot()
		rec := newStatusRecorder(w)
		holder := &alertRequest{}
		r = r.WithContext(context.WithValue(r.Context(), alertRequestKey{}, holder))

		report := func(status int, detail, stack string) {
			route, tenantID := holder.route(r.URL.Path), holder.tenant()
			if status >= http.StatusBadRequest {
				sendAlert(notifier, serviceName, alertContext{
					Method: r.Method, Route: route, Status: status, TenantID: tenantID,
					Detail: detail, Stack: stack, Prior: prior,
				})
			}
			recent.Add(RequestSnapshot{Method: r.Method, Path: route, Status: status, TenantID: tenantID, At: time.Now()})
		}

		defer func() {
			if rerr := recover(); rerr != nil {
				report(http.StatusInternalServerError, fmt.Sprintf("panic: %v", rerr), truncate(string(debug.Stack()), alertStackCapBytes))
				if !rec.wroteHeader {
					WriteError(w, http.StatusInternalServerError, "internal server error")
				}
			}
		}()

		next.ServeHTTP(rec, r)
		report(rec.status, "", "")
	})
}

type alertContext struct {
	Method   string
	Route    string
	Status   int
	TenantID string
	Detail   string
	Stack    string
	Prior    []RequestSnapshot
}

func sendAlert(notifier *alert.NtfyClient, serviceName string, a alertContext) {
	tenant := a.TenantID
	if tenant == "" {
		tenant = "-"
	}

	// Recent requests are process-wide: only the same tenant's may appear in its alert.
	var samePrior []RequestSnapshot
	for _, p := range a.Prior {
		if p.TenantID == a.TenantID {
			p.Path = routeTemplate(p.Path)
			samePrior = append(samePrior, p)
		}
	}

	var body strings.Builder
	fmt.Fprintf(&body, "%s %s -> %d (tenant=%s)\n", a.Method, a.Route, a.Status, tenant)
	if a.Detail != "" {
		fmt.Fprintf(&body, "\n%s\n", a.Detail)
	}
	if a.Stack != "" {
		fmt.Fprintf(&body, "\nstack:\n%s\n", a.Stack)
	}
	fmt.Fprintf(&body, "\nlast %d requests before this (same tenant):\n%s", len(samePrior), formatRecentRequests(samePrior))

	priority, tag := 3, "warning"
	if a.Status >= http.StatusInternalServerError || a.Stack != "" {
		priority, tag = 5, "rotating_light"
	}
	title := redact(fmt.Sprintf("%s: %d %s %s", serviceName, a.Status, a.Method, a.Route))
	message := redact(body.String())

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := notifier.Send(ctx, title, message, priority, tag); err != nil {
			slog.Default().Warn("error_alert_send_failed", "error", err.Error())
		}
	}()
}
