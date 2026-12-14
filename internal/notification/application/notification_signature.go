package application

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/truckmoov/services-go/internal/notification/domain"
	"github.com/truckmoov/services-go/pkg/eventbus"
)

var (
	errSigningNotConfigured = errors.New("event signing secret is not configured")
	errBadSignature         = errors.New("notification event signature is missing or wrong")
	errSubjectTenant        = errors.New("notification event tenant does not match its subject")
)

const signatureSeparator = "\x1f"

func dataText(data map[string]any, key string) string {
	value, _ := data[key].(string)
	return value
}

// Must match notificationSignature in the TypeScript services.
func SignatureFor(secret string, envelope eventbus.EventEnvelope) string {
	fields := []string{
		"notification.send.v1",
		envelope.TenantID,
		envelope.ID,
		dataText(envelope.Data, "channel"),
		dataText(envelope.Data, "recipient"),
		dataText(envelope.Data, "notification_type"),
		dataText(envelope.Data, "content"),
	}
	if digest := domain.AttachmentsDigest(envelope.Data["attachments"]); digest != "" {
		fields = append(fields, digest)
	}
	if key := dataText(envelope.Data, "dedupe_key"); key != "" {
		fields = append(fields, "dedupe_key="+key)
	}
	if link := dataText(envelope.Data, "image_url"); link != "" {
		fields = append(fields, "image_url="+link)
	}
	payload := strings.Join(fields, signatureSeparator)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

func verifyNotification(secret string, envelope eventbus.EventEnvelope) error {
	if secret == "" {
		return errSigningNotConfigured
	}
	parts := strings.Split(envelope.Subject, ".")
	if len(parts) != 4 || parts[0] != "tm" || parts[1] == "" || parts[1] != envelope.TenantID {
		return errSubjectTenant
	}
	expected := SignatureFor(secret, envelope)
	if !hmac.Equal([]byte(expected), []byte(envelope.Signature)) {
		return errBadSignature
	}
	return nil
}
