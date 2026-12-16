package domain

import (
	"errors"
	"strings"
	"time"
)

const (
	NotificationTypeGeneric            = "generic"
	NotificationTypeKycDecision        = "kyc_decision"
	NotificationTypeComplianceReminder = "compliance_reminder"
	NotificationTypeJobAssignment      = "job_assignment"
	NotificationTypeCampaign           = "campaign"
	NotificationTypeSpendingLimit      = "spending_limit"
)

const (
	NotificationTypeInstallerJobAssigned              = "job_assigned"
	NotificationTypeInstallerJobUpdated               = "job_updated"
	NotificationTypeInstallerJobReminder              = "job_reminder"
	NotificationTypeInstallerJobCancelled             = "job_cancelled"
	NotificationTypeInstallerIssueResolved            = "issue_resolved"
	NotificationTypeInstallerDeviceVerified           = "device_verified"
	NotificationTypeInstallerDeviceVerificationFailed = "device_verification_failed"
)

const NotificationTypeInstallerEnRoute = "installer_en_route"

type DeliveryLogEntry struct {
	ID                 string
	TenantID           string
	NotificationType   string
	Channel            string
	Recipient          string
	Subject            string
	Content            string
	Status             string
	ProviderMessageID  string
	FailureReason      string
	Purpose            string
	Parts              int
	RecipientNetwork   string
	ProviderResponseID string
	CreatedAt          time.Time
	UpdatedAt          time.Time
	DeliveredAt        *time.Time
}

func NewDeliveryLogEntry(params DeliveryLogEntry) (DeliveryLogEntry, error) {
	if strings.TrimSpace(params.ID) == "" {
		return DeliveryLogEntry{}, errors.New("id is required")
	}
	if strings.TrimSpace(params.TenantID) == "" {
		return DeliveryLogEntry{}, errors.New("tenant id is required")
	}
	if strings.TrimSpace(params.Channel) == "" {
		return DeliveryLogEntry{}, errors.New("channel is required")
	}
	if strings.TrimSpace(params.Recipient) == "" {
		return DeliveryLogEntry{}, errors.New("recipient is required")
	}

	entry := params
	if strings.TrimSpace(entry.NotificationType) == "" {
		entry.NotificationType = NotificationTypeGeneric
	}
	if strings.TrimSpace(entry.Status) == "" {
		entry.Status = StatusQueued
	}
	return entry, nil
}

type DeliveryLogFilters struct {
	NotificationType string
	Channel          string
	Status           string
	Limit            int
	Offset           int
}
