package domain

import (
	"errors"
	"strings"
	"time"
)

const (
	CampaignStatusDraft         = "draft"
	CampaignStatusScheduled     = "scheduled"
	CampaignStatusSending       = "sending"
	CampaignStatusCompleted     = "completed"
	CampaignStatusFailed        = "failed"
	CampaignStatusCancelled     = "cancelled"
	CampaignStatusPausedNoFunds = "paused_no_funds"
)

const (
	RecipientStateQueued     = "queued"
	RecipientStateSending    = "sending"
	RecipientStateSent       = "sent"
	RecipientStateDelivered  = "delivered"
	RecipientStateRead       = "read"
	RecipientStateFailed     = "failed"
	RecipientStateSuppressed = "suppressed"
)

var campaignChannels = map[string]bool{"whatsapp": true, "sms": true, "email": true}

func IsCampaignChannel(channel string) bool {
	return campaignChannels[strings.ToLower(strings.TrimSpace(channel))]
}

func ChannelReportsRead(channel string) bool {
	return strings.ToLower(strings.TrimSpace(channel)) == "whatsapp"
}

type Campaign struct {
	ID                  string
	TenantID            string
	Name                string
	Channels            []string
	Bodies              map[string]string
	TemplateName        string
	Status              string
	ScheduledFor        *time.Time
	ConsecutiveRefusals int
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

func NewCampaign(params Campaign) (Campaign, error) {
	if strings.TrimSpace(params.ID) == "" {
		return Campaign{}, errors.New("campaign id is required")
	}
	if strings.TrimSpace(params.TenantID) == "" {
		return Campaign{}, errors.New("tenant id is required")
	}
	if strings.TrimSpace(params.Name) == "" {
		return Campaign{}, errors.New("campaign name is required")
	}
	if len(params.Channels) == 0 {
		return Campaign{}, errors.New("at least one channel is required")
	}

	normalized := make([]string, 0, len(params.Channels))
	seen := map[string]bool{}
	for _, channel := range params.Channels {
		lower := strings.ToLower(strings.TrimSpace(channel))
		if !IsCampaignChannel(lower) {
			return Campaign{}, errors.New("channel must be one of: whatsapp, sms, email")
		}
		if seen[lower] {
			continue
		}
		seen[lower] = true
		normalized = append(normalized, lower)
	}

	bodies := map[string]string{}
	for _, channel := range normalized {
		body := strings.TrimSpace(params.Bodies[channel])
		if body == "" {
			return Campaign{}, errors.New("a message body is required for every selected channel")
		}
		bodies[channel] = body
	}

	if seen["whatsapp"] && strings.TrimSpace(params.TemplateName) == "" {
		return Campaign{}, errors.New("a WhatsApp campaign needs an approved template")
	}

	status := params.Status
	if status == "" {
		status = CampaignStatusDraft
	}

	return Campaign{
		ID:           strings.TrimSpace(params.ID),
		TenantID:     strings.TrimSpace(params.TenantID),
		Name:         strings.TrimSpace(params.Name),
		Channels:     normalized,
		Bodies:       bodies,
		TemplateName: strings.TrimSpace(params.TemplateName),
		Status:       status,
		ScheduledFor: params.ScheduledFor,
		CreatedAt:    params.CreatedAt,
		UpdatedAt:    params.UpdatedAt,
	}, nil
}

type CampaignRecipient struct {
	ID                string
	CampaignID        string
	TenantID          string
	DriverID          string
	Channel           string
	Destination       string
	State             string
	ProviderMessageID string
	FailureReason     string
	Interrupted       bool
	AutoRetried       bool
	SentAt            *time.Time
	DeliveredAt       *time.Time
	ReadAt            *time.Time
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

func (r CampaignRecipient) CanRetry() bool {
	return r.State == RecipientStateFailed
}

func ChannelReportsMessageID(channel string) bool {
	return strings.ToLower(strings.TrimSpace(channel)) == "whatsapp"
}

func (r CampaignRecipient) IsTerminal() bool {
	switch r.State {
	case RecipientStateFailed, RecipientStateSuppressed, RecipientStateRead:
		return true
	case RecipientStateDelivered:
		return !ChannelReportsRead(r.Channel)
	default:
		return false
	}
}

type CampaignProgress struct {
	Recipients int
	Sent       int
	Delivered  int
	Read       int
	Failed     int
}

func SummarizeRecipients(recipients []CampaignRecipient) CampaignProgress {
	progress := CampaignProgress{Recipients: len(recipients)}
	for _, recipient := range recipients {
		switch recipient.State {
		case RecipientStateFailed, RecipientStateSuppressed:
			progress.Failed++
		case RecipientStateSent:
			progress.Sent++
		case RecipientStateDelivered:
			progress.Sent++
			progress.Delivered++
		case RecipientStateRead:
			progress.Sent++
			progress.Delivered++
			progress.Read++
		}
	}
	return progress
}

func ResolveCampaignStatus(recipients []CampaignRecipient) string {
	if len(recipients) == 0 {
		return CampaignStatusFailed
	}

	terminal, failed := 0, 0
	for _, recipient := range recipients {
		if recipient.IsTerminal() {
			terminal++
		}
		if recipient.State == RecipientStateFailed || recipient.State == RecipientStateSuppressed {
			failed++
		}
	}

	if terminal < len(recipients) {
		return CampaignStatusSending
	}
	if failed == len(recipients) {
		return CampaignStatusFailed
	}
	return CampaignStatusCompleted
}
