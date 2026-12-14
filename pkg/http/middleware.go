package httpx

import (
	"context"
	"crypto/subtle"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

func WithLogging(next http.Handler, log *slog.Logger) http.Handler {
	sampleEvery := 0
	if v, err := strconv.Atoi(os.Getenv("HTTP_ACCESS_LOG_SAMPLE")); err == nil && v > 0 {
		sampleEvery = v
	}
	var sampled atomic.Uint64
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := newStatusRecorder(w)
		next.ServeHTTP(rec, r)
		duration := time.Since(start)
		status := rec.statusOrOK()
		// Errors and slow requests only: a log line per request swamps Loki and blocks handlers on stdout.
		if status >= http.StatusInternalServerError || duration >= 500*time.Millisecond {
			log.Warn("http_request", "method", r.Method, "path", r.URL.Path, "status", status, "duration_ms", duration.Milliseconds())
			return
		}
		if sampleEvery > 0 && sampled.Add(1)%uint64(sampleEvery) == 0 {
			log.Info("http_request_sample", "method", r.Method, "path", r.URL.Path, "status", status, "duration_ms", duration.Milliseconds())
			return
		}
		if log.Enabled(context.Background(), slog.LevelDebug) {
			log.Debug("http_request", "method", r.Method, "path", r.URL.Path, "status", status, "duration_ms", duration.Milliseconds())
		}
	})
}

// WithAPIKey refuses everything when no key is configured, unless allowOpen (development only).
func WithAPIKey(next http.Handler, apiKey string, allowOpen bool) http.Handler {
	if apiKey == "" {
		if allowOpen {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			WriteError(w, http.StatusServiceUnavailable, "api key is not configured")
		})
	}
	expected := []byte(apiKey)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Api-Key")), expected) != 1 {
			WriteError(w, http.StatusUnauthorized, "invalid or missing api key")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func WithCORS(next http.Handler, allowedOrigins []string) http.Handler {
	normalizedOrigins := normalizeOrigins(allowedOrigins)
	allowAllOrigins := normalizedOrigins["*"]

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		isAllowedOrigin := origin != "" && (allowAllOrigins || normalizedOrigins[origin])

		if isAllowedOrigin {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Allow-Methods", "GET,HEAD,PUT,PATCH,POST,DELETE,OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type,Authorization,Idempotency-Key,x-user-role")
			w.Header().Add("Vary", "Origin")
		}

		if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		next.ServeHTTP(w, r)
	})
}

func normalizeOrigins(origins []string) map[string]bool {
	normalized := map[string]bool{}
	for _, origin := range origins {
		candidate := strings.TrimSpace(origin)
		if candidate == "" {
			continue
		}
		normalized[candidate] = true
	}

	if len(normalized) == 0 {
		normalized["http://localhost:5173"] = true
		normalized["http://127.0.0.1:5173"] = true
	}

	return normalized
}
