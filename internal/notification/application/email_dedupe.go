package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"strings"
	"time"

	"github.com/truckmoov/services-go/internal/notification/domain"
)

const (
	DefaultEmailDedupeWindow      = 10 * time.Minute
	DefaultEmailEventDedupeWindow = 24 * time.Hour
)

// EmailDeduper drops an email that already went to the same inbox: the same
// content within window, or the same event id or caller key within eventWindow.
// A store error lets the email through.
type EmailDeduper struct {
	claims      EventClaimStore
	window      time.Duration
	eventWindow time.Duration
	log         *slog.Logger
}

func NewEmailDeduper(claims EventClaimStore, window, eventWindow time.Duration, log *slog.Logger) *EmailDeduper {
	if window <= 0 {
		window = DefaultEmailDedupeWindow
	}
	if eventWindow <= 0 {
		eventWindow = DefaultEmailEventDedupeWindow
	}
	if log == nil {
		log = slog.Default()
	}
	return &EmailDeduper{claims: claims, window: window, eventWindow: eventWindow, log: log}
}

// EmailContentKey is the same for the same recipient inbox, subject, body and attachments.
func EmailContentKey(recipient, content string, attachments []domain.Attachment) string {
	subject, body, _ := strings.Cut(content, "\n\n")
	bodySum := sha256.Sum256([]byte(body))
	hash := sha256.New()
	for _, part := range []string{normalizeEmailAddress(recipient), subject, hex.EncodeToString(bodySum[:]), attachmentsHash(attachments)} {
		hash.Write([]byte(part))
		hash.Write([]byte{0x1f})
	}
	return "email-content:" + hex.EncodeToString(hash.Sum(nil))
}

// claimContent returns false when the email is a duplicate. release gives the claim back after a failed send.
func (d *EmailDeduper) claimContent(ctx context.Context, kind, recipient, content string, attachments []domain.Attachment) (bool, func()) {
	if d == nil {
		return true, func() {}
	}
	return d.claim(ctx, EmailContentKey(recipient, content, attachments), d.window, "content", kind, recipient)
}

func (d *EmailDeduper) claimEvent(ctx context.Context, key, reason, kind, recipient string) (bool, func()) {
	if d == nil || key == "" {
		return true, func() {}
	}
	return d.claim(ctx, "email-"+reason+":"+key, d.eventWindow, reason, kind, recipient)
}

func (d *EmailDeduper) claim(ctx context.Context, key string, ttl time.Duration, reason, kind, recipient string) (bool, func()) {
	noop := func() {}
	if d.claims == nil {
		return true, noop
	}
	claimed, err := d.claims.Claim(ctx, key, ttl)
	if err != nil {
		d.log.Warn("email_dedupe_unavailable", "kind", kind, "recipient_hash", HashRecipient(recipient), "error", err)
		return true, noop
	}
	if !claimed {
		d.log.Info("email_deduplicated", "kind", kind, "reason", reason, "recipient_hash", HashRecipient(recipient))
		return false, noop
	}
	return true, func() { _ = d.claims.Release(context.WithoutCancel(ctx), key) }
}

// HashRecipient lets logs tell recipients apart without holding the address.
func HashRecipient(recipient string) string {
	sum := sha256.Sum256([]byte(normalizeEmailAddress(recipient)))
	return hex.EncodeToString(sum[:])[:16]
}

func normalizeEmailAddress(recipient string) string {
	return strings.ToLower(strings.TrimSpace(recipient))
}

func attachmentsHash(attachments []domain.Attachment) string {
	if len(attachments) == 0 {
		return ""
	}
	hash := sha256.New()
	for _, attachment := range attachments {
		hash.Write([]byte(attachment.Filename))
		hash.Write([]byte{0x1f})
		hash.Write([]byte(attachment.ContentType))
		hash.Write([]byte{0x1f})
		hash.Write(attachment.Data)
		hash.Write([]byte{0x1e})
	}
	return hex.EncodeToString(hash.Sum(nil))
}
