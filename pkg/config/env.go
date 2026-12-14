package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

func getEnv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func getFirstEnv(keys []string, fallback string) string {
	for _, key := range keys {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			return value
		}
	}
	return fallback
}

func normalizeEnv(v string) string {
	return strings.ToLower(strings.TrimSpace(v))
}

func getEnvInt(key string, fallback int) int {
	return parsedEnv(os.Getenv(key), fallback, strconv.Atoi)
}

func getEnvFloat(key string, fallback float64) float64 {
	return parsedEnv(os.Getenv(key), fallback, func(v string) (float64, error) { return strconv.ParseFloat(v, 64) })
}

func getEnvBoolStrict(key string, fallback bool) bool {
	return parsedEnv(strings.TrimSpace(os.Getenv(key)), fallback, strconv.ParseBool)
}

func parsedEnv[T any](value string, fallback T, parse func(string) (T, error)) T {
	if value == "" {
		return fallback
	}
	parsed, err := parse(value)
	if err != nil {
		return fallback
	}
	return parsed
}

// getEnvEnforce is on unless the value is "log", so a missing setting never leaves a service open.
func getEnvEnforce(key string) bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv(key)), "log")
}

// getEnvDuration returns an error rather than the fallback for a bad value, so Validate can refuse to start.
func getEnvDuration(key string, fallback time.Duration) (time.Duration, error) {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback, nil
	}
	parsed, err := time.ParseDuration(value)
	if err != nil {
		return fallback, fmt.Errorf("%s must be a Go duration such as 5m: %w", key, err)
	}
	if parsed <= 0 {
		return fallback, fmt.Errorf("%s must be greater than zero, got %q", key, value)
	}
	return parsed, nil
}

func parseCSVEnv(key, fallback string) []string {
	parts := strings.Split(getEnv(key, fallback), ",")
	filtered := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			filtered = append(filtered, trimmed)
		}
	}
	return filtered
}
