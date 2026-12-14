package application

import (
	"context"
	"errors"
	"strings"
)

var ErrInsufficientFunds = errors.New("wallet balance does not cover this send")

var ErrChannelDisabled = errors.New("channel is disabled")

type UsageCharge struct {
	TenantID  string
	Channel   string
	Quantity  int
	Reason    string
	Reference string
}

type UsageCharger interface {
	Charge(ctx context.Context, charge UsageCharge) error
}

// Channels absent here send without a charge; email rides the tenant's own mail server.
var billableChannels = map[string]bool{
	"sms":      true,
	"whatsapp": true,
}

const systemMessagePrefix = "sysmsg-"

const alertSMSPrefix = "sms_alert_"

func isSystemManagedMessage(id string) bool {
	return strings.HasPrefix(id, systemMessagePrefix) || strings.HasPrefix(id, alertSMSPrefix)
}

func IsBillable(channel string) bool {
	return billableChannels[channel]
}
