package domain

import (
	"errors"
	"strings"
	"time"
)

const ChannelPush = "push"

const (
	PushKindAlert        = "alert"
	PushKindJob          = "job"
	PushKindJobOffer     = "job_offer"
	PushKindTicket       = "ticket"
	PushKindConversation = "conversation"
	PushKindVehicle      = "vehicle"
	PushKindDevice       = "device"
	PushKindDeviceDigest = "device_insights"
)

type PushDevice struct {
	Token      string
	TenantID   string
	UserID     string
	Platform   string
	AppVersion string
	CreatedAt  time.Time
	LastSeenAt time.Time
}

var ErrInvalidPushDevice = errors.New("token and a platform of ios or android are required")

func (d PushDevice) Validate() error {
	if strings.TrimSpace(d.Token) == "" || len(d.Token) > 4096 || len(d.AppVersion) > 64 {
		return ErrInvalidPushDevice
	}
	if d.Platform != "ios" && d.Platform != "android" {
		return ErrInvalidPushDevice
	}
	if strings.TrimSpace(d.TenantID) == "" || strings.TrimSpace(d.UserID) == "" {
		return errors.New("tenant and user are required")
	}
	return nil
}

type PushMessage struct {
	Title       string `json:"title"`
	Body        string `json:"body"`
	Kind        string `json:"kind"`
	ID          string `json:"id"`
	CollapseKey string `json:"collapseKey"`
	Category    string `json:"category"`
	DeliveryID  string `json:"deliveryId,omitempty"`
	Link        string `json:"link,omitempty"`
}
