package eventbus

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const (
	dlqPrefix = "tm.system.dlq."
	dlqTenant = "system"
	dlqType   = "system.dlq"
)

func newEventID() string {
	raw := make([]byte, 16)
	_, _ = rand.Read(raw) // never fails since Go 1.24
	return hex.EncodeToString(raw)
}

// deadLetterSubject keeps the event part of the original subject inside the
// stream's tm.*.> capture, and refuses to dead-letter a dead letter.
func deadLetterSubject(original string) (string, bool) {
	parts := strings.Split(original, ".")
	if len(parts) < 3 || strings.HasPrefix(original, dlqPrefix) {
		return "", false
	}
	return dlqPrefix + strings.Join(parts[2:], "."), true
}

func deadLetterEnvelope(original EventEnvelope, subject string, attempts uint64, lastErr error, at time.Time) EventEnvelope {
	return EventEnvelope{
		ID:         newEventID(),
		Type:       dlqType,
		Version:    1,
		OccurredAt: at,
		TenantID:   dlqTenant,
		Data: map[string]any{
			"original_subject": subject,
			"attempts":         attempts,
			"last_error":       errString(lastErr),
			"failed_at":        at.UTC().Format(time.RFC3339),
			"original":         original,
		},
	}
}

func (b *natsEventBus) deadLetter(msgSubject string, original EventEnvelope, attempts uint64, lastErr error) error {
	subject, ok := deadLetterSubject(msgSubject)
	if !ok {
		return fmt.Errorf("no dead-letter subject for %q", msgSubject)
	}
	payload, err := json.Marshal(b.sign(subject, deadLetterEnvelope(original, msgSubject, attempts, lastErr, time.Now())))
	if err != nil {
		return fmt.Errorf("marshal dead letter: %w", err)
	}
	if _, err := b.js.Publish(subject, payload); err != nil {
		return fmt.Errorf("publish dead letter to %s: %w", subject, err)
	}
	return nil
}
