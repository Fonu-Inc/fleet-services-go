package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/truckmoov/services-go/internal/notification/domain"
	"github.com/truckmoov/services-go/pkg/identity"
)

const (
	defaultOTPDedupWindow = 45 * time.Second
	StatusSuppressed      = "suppressed"
)

var ErrInvalidInternalSend = errors.New("invalid internal send")

// InternalSendCommand is a platform message another service needs an answer
// for now, such as an onboarding code the applicant is waiting on.
type InternalSendCommand struct {
	Channel          string
	To               string
	Subject          string
	Body             string
	ContentType      string
	NotificationType string
	OTP              string
	DedupeKey        string
}

type InternalSendResult struct {
	MessageID         string
	Status            string
	ProviderMessageID string
}

// InternalSendUseCase sends inline for the system tenant. A repeat of the same
// code to the same person inside the window is answered without a send.
type InternalSendUseCase struct {
	send        *SendMessageUseCase
	dedupe      EventClaimStore
	dedupWindow time.Duration
	log         *slog.Logger
}

func NewInternalSendUseCase(send *SendMessageUseCase, dedupe EventClaimStore, dedupWindow time.Duration, log *slog.Logger) *InternalSendUseCase {
	if dedupWindow <= 0 {
		dedupWindow = defaultOTPDedupWindow
	}
	if log == nil {
		log = slog.Default()
	}
	return &InternalSendUseCase{send: send, dedupe: dedupe, dedupWindow: dedupWindow, log: log}
}

func (u *InternalSendUseCase) Execute(ctx context.Context, command InternalSendCommand) (InternalSendResult, error) {
	channel := strings.ToLower(strings.TrimSpace(command.Channel))
	to := strings.TrimSpace(command.To)
	body := strings.TrimSpace(command.Body)
	if (channel != "email" && channel != "sms") || to == "" || body == "" {
		return InternalSendResult{}, ErrInvalidInternalSend
	}
	content := body
	if subject := strings.TrimSpace(command.Subject); channel == "email" && subject != "" {
		content = subject + "\n\n" + body
	}
	otp := strings.TrimSpace(command.OTP)

	dedupeKey := ""
	if otp != "" && u.dedupe != nil {
		dedupeKey = OTPDedupKey(command.DedupeKey, channel, to, otp)
		claimed, err := u.dedupe.Claim(ctx, dedupeKey, u.dedupWindow)
		if err != nil {
			u.log.Warn("otp_dedup_unavailable", "error", err.Error())
			dedupeKey = ""
		} else if !claimed {
			u.log.Info("otp_duplicate_suppressed", "channel", channel)
			return InternalSendResult{Status: StatusSuppressed}, nil
		}
	}

	message, err := u.send.Execute(ctx, SendMessageCommand{
		TenantID:         identity.SystemTenantID,
		Channel:          channel,
		Recipient:        to,
		Content:          content,
		NotificationType: command.NotificationType,
		SystemManaged:    true,
		ContentType:      command.ContentType,
		OTP:              otp,
	})
	if err != nil {
		if dedupeKey != "" {
			// Give the slot back so the person's retry is not blocked.
			_ = u.dedupe.Release(ctx, dedupeKey)
		}
		return InternalSendResult{MessageID: message.ID, Status: domain.StatusFailed}, err
	}
	return InternalSendResult{MessageID: message.ID, Status: message.Status, ProviderMessageID: message.ProviderMessageID}, nil
}

// OTPDedupKey is otp:dedup:<scope>:<normalised to>:<sha256(otp)[:16]>, the
// shape auth's UnifiedSmsService used, so the window carries over unchanged.
func OTPDedupKey(scope, channel, to, otp string) string {
	recipient := strings.ToLower(strings.TrimSpace(to))
	if channel == "sms" {
		recipient = domain.NormalizeSMSRecipient(to)
	}
	sum := sha256.Sum256([]byte(strings.TrimSpace(otp)))
	fingerprint := hex.EncodeToString(sum[:])[:16]
	if scope = strings.TrimSpace(scope); scope != "" {
		return "otp:dedup:" + scope + ":" + recipient + ":" + fingerprint
	}
	return "otp:dedup:" + recipient + ":" + fingerprint
}
