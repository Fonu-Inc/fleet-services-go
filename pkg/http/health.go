package httpx

import (
	"context"
	"net/http"
	"sort"
	"time"
)

type ReadinessCheck struct {
	Name  string
	Probe func(ctx context.Context) error
}

const readinessProbeTimeout = 3 * time.Second

// ReadinessHandler answers 503 naming each failed dependency. Liveness stays
// dependency-free, so a dependency outage never restarts the pod.
func ReadinessHandler(service string, checks ...ReadinessCheck) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		results := make(map[string]string, len(checks))
		timings := make(map[string]int64, len(checks))
		ready := true

		for _, check := range checks {
			ctx, cancel := context.WithTimeout(r.Context(), readinessProbeTimeout)
			start := time.Now()
			err := check.Probe(ctx)
			timings[check.Name] = time.Since(start).Milliseconds()
			cancel()
			if err != nil {
				ready = false
				results[check.Name] = err.Error()
				continue
			}
			results[check.Name] = "ok"
		}

		if !ready {
			WriteError(w, http.StatusServiceUnavailable, "service not ready", failedChecks(results)...)
			return
		}
		WriteOK(w, http.StatusOK, map[string]any{
			"ready":      true,
			"service":    service,
			"checks":     results,
			"timings_ms": timings,
		})
	}
}

func failedChecks(results map[string]string) []string {
	failed := make([]string, 0, len(results))
	for name, result := range results {
		if result != "ok" {
			failed = append(failed, name+": "+result)
		}
	}
	sort.Strings(failed)
	return failed
}
