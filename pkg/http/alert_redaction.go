package httpx

import (
	"regexp"
	"strings"
)

var (
	jwtPattern    = regexp.MustCompile(`[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`)
	bearerPattern = regexp.MustCompile(`(?i)(bearer|authorization)\s*[:=]?\s*\S+`)
	emailPattern  = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)
	idSegment     = regexp.MustCompile(`^[0-9a-fA-F-]{8,}$|^\d+$`)
)

// redact strips token- and email-shaped text before an alert leaves the process.
func redact(s string) string {
	s = jwtPattern.ReplaceAllString(s, "[REDACTED_TOKEN]")
	s = bearerPattern.ReplaceAllString(s, "[REDACTED_AUTH]")
	return emailPattern.ReplaceAllString(s, "[REDACTED_EMAIL]")
}

// routeTemplate collapses id-looking path segments so alerts name no records.
func routeTemplate(path string) string {
	segments := strings.Split(path, "/")
	for i, seg := range segments {
		if idSegment.MatchString(seg) {
			segments[i] = ":id"
		}
	}
	return strings.Join(segments, "/")
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "\n...(truncated)"
}
