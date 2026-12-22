package domain

import (
	"context"
	"strings"
	"time"
	"unicode/utf16"
)

const (
	SMSOutcomeAccepted = "accepted"
	SMSOutcomeRejected = "rejected"
)

// MessageUsage says why a message is sent and on whose behalf; every field may be empty.
type MessageUsage struct {
	Purpose     string
	TenantID    string
	SubjectType string
	SubjectID   string
	// MessageID is the reference the wallet was charged under.
	MessageID string
	ActorID   string
	Retry     bool
}

type messageUsageKey struct{}

func WithMessageUsage(ctx context.Context, usage MessageUsage) context.Context {
	return context.WithValue(ctx, messageUsageKey{}, usage)
}

func MessageUsageFrom(ctx context.Context) MessageUsage {
	usage, _ := ctx.Value(messageUsageKey{}).(MessageUsage)
	return usage
}

type MessageUsageRecorded struct {
	Channel            string
	Provider           string
	Reference          string
	ProviderResponseID string
	MessageID          string
	TenantID           string
	Purpose            string
	SubjectType        string
	SubjectID          string
	Parts              int
	RecipientNetwork   string
	Outcome            string
	Retry              bool
	ActorID            string
	MessageType        string
	TemplateName       string
	OccurredAt         time.Time
}

type MessageUsageOutcome struct {
	Channel    string
	Provider   string
	Reference  string
	TenantID   string
	Outcome    string
	OccurredAt time.Time
}

const (
	gsm7Basic    = "@£$¥èéùìòÇ\nØø\rÅåΔ_ΦΓΛΩΠΨΣΘΞÆæßÉ !\"#¤%&'()*+,-./0123456789:;<=>?¡ABCDEFGHIJKLMNOPQRSTUVWXYZÄÖÑÜ§¿abcdefghijklmnopqrstuvwxyzäöñüà"
	gsm7Extended = "^{}\\[~]|€\f"
)

// SMSParts counts billable segments: GSM-7 160 single / 153 per part, otherwise UCS-2 70 / 67.
func SMSParts(body string) int {
	if body == "" {
		return 0
	}
	septets, gsm := 0, true
	for _, r := range body {
		switch {
		case strings.ContainsRune(gsm7Basic, r):
			septets++
		case strings.ContainsRune(gsm7Extended, r):
			septets += 2
		default:
			gsm = false
		}
		if !gsm {
			break
		}
	}
	if gsm {
		return segments(septets, 160, 153)
	}
	return segments(len(utf16.Encode([]rune(body))), 70, 67)
}

func segments(units, single, multi int) int {
	if units <= single {
		return 1
	}
	return (units + multi - 1) / multi
}

const NetworkUnknown = "unknown"

// Prefix-based: a ported number keeps its original network's prefix.
var nigerianNetworkPrefixes = map[string]string{
	"07025": "mtn", "07026": "mtn", "0703": "mtn", "0704": "mtn", "0706": "mtn", "0707": "mtn",
	"0803": "mtn", "0806": "mtn", "0810": "mtn", "0813": "mtn", "0814": "mtn", "0816": "mtn",
	"0903": "mtn", "0906": "mtn", "0913": "mtn", "0916": "mtn",
	"0701": "airtel", "0708": "airtel", "0802": "airtel", "0808": "airtel", "0812": "airtel",
	"0901": "airtel", "0902": "airtel", "0904": "airtel", "0907": "airtel", "0911": "airtel", "0912": "airtel",
	"0705": "glo", "0805": "glo", "0807": "glo", "0811": "glo", "0815": "glo", "0905": "glo", "0915": "glo",
	"0809": "9mobile", "0817": "9mobile", "0818": "9mobile", "0908": "9mobile", "0909": "9mobile",
}

func RecipientNetwork(recipient string) string {
	normalized := NormalizeSMSRecipient(recipient)
	if len(normalized) != 13 || !strings.HasPrefix(normalized, "234") {
		return NetworkUnknown
	}
	national := "0" + normalized[3:]
	if network, ok := nigerianNetworkPrefixes[national[:5]]; ok {
		return network
	}
	if network, ok := nigerianNetworkPrefixes[national[:4]]; ok {
		return network
	}
	return NetworkUnknown
}
