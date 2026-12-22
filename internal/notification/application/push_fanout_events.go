package application

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/truckmoov/services-go/internal/notification/domain"
	"github.com/truckmoov/services-go/pkg/eventbus"
)

func (f *PushFanout) HandleAlert(ctx context.Context, envelope eventbus.EventEnvelope) error {
	alertType := dataString(envelope, "alert_type")
	severity := dataString(envelope, "severity")
	vehicleID := dataString(envelope, "vehicle_id")
	violation := alertType == "violation"
	if !violation && severityRank[severity] < severityRank["medium"] {
		return nil
	}
	id := envelope.ID
	preference := "incidentAlerts"
	if alertType == "tracker_offline" {
		preference = "deviceOffline"
	} else if strings.HasPrefix(alertType, "geofence_") {
		preference = "geofenceAlerts"
	} else if strings.HasPrefix(alertType, "fuel_") {
		preference = "fuelAlerts"
	}
	title := humanize(alertType)
	if zone := dataString(envelope, "zoneName"); zone != "" {
		title += " · " + zone
	}
	body := strings.ToUpper(severity[:1]) + severity[1:] + " severity vehicle alert"
	coalesceKey := "alert:" + vehicleID + ":" + alertType
	if violation {
		if rule := dataString(envelope, "rule_name"); rule != "" {
			title = "Violation · " + rule
		}
		body = fmt.Sprintf("%s (limit %s)", dataString(envelope, "recorded_value"), dataString(envelope, "threshold"))
		coalesceKey += ":" + dataString(envelope, "violation_type")
	}
	event := pushEvent{
		tenantID:    envelope.TenantID,
		eventID:     envelope.ID,
		actorID:     actorID(envelope),
		audience:    audienceOps,
		permission:  "tenant.alerts.read",
		vehicleID:   vehicleID,
		preference:  preference,
		coalesceKey: coalesceKey,
		message: domain.PushMessage{
			Title:    title,
			Body:     body,
			Kind:     domain.PushKindAlert,
			ID:       id,
			Category: "alerts",
		},
	}
	pushErr := f.deliver(ctx, event)
	if !violation && severityRank[severity] < severityRank["high"] {
		return pushErr
	}
	return errors.Join(pushErr, f.deliverSMS(ctx, event, severity))
}

func (f *PushFanout) deliverSMS(ctx context.Context, event pushEvent, severity string) error {
	recipients, err := f.recipients.Recipients(ctx, event.tenantID)
	if err != nil {
		return fmt.Errorf("read sms recipients: %w", err)
	}
	body := truncate(fmt.Sprintf("FleetPro %s alert: %s. Open FleetPro for details.", severity, event.message.Title), 160)
	var failures int
	for _, recipient := range recipients {
		phone := strings.TrimSpace(recipient.PhoneNumber)
		if phone == "" || !recipient.Preferences["smsAlerts"] || !preferenceOn(recipient, event.preference) {
			continue
		}
		if !f.inAudience(ctx, event, recipient) {
			continue
		}
		messageID := alertSMSPrefix + strings.ReplaceAll(event.eventID+"_"+recipient.ID, "|", "_")
		key := strings.Join([]string{"sms_alert", event.eventID, recipient.ID}, "|")
		if _, sendErr := sendOnce(ctx, f.claims, key, func() error {
			coalesce := "sms-coalesce|" + recipient.ID + "|" + event.coalesceKey
			first, claimErr := f.claims.Claim(ctx, coalesce, f.limits.CoalesceWindow)
			if claimErr != nil || !first {
				return claimErr
			}
			_, sendErr := f.send.Execute(ctx, SendMessageCommand{
				TenantID:         event.tenantID,
				Channel:          "sms",
				Recipient:        phone,
				Content:          body,
				NotificationType: "alert_sms",
				MessageID:        messageID,
				SystemManaged:    true,
			})
			if sendErr != nil {
				warnOnError("event_claim_release_failed", f.claims.Release(ctx, coalesce))
			}
			return sendErr
		}); sendErr != nil {
			failures++
			f.log.Warn("alert_sms_failed", "event_id", event.eventID, "error", sendErr)
		}
	}
	if failures > 0 {
		return fmt.Errorf("alert sms %s: %d recipient(s) failed", event.eventID, failures)
	}
	return nil
}

var jobStatusTitles = map[string]string{
	"assigned":  "Job assigned",
	"cancelled": "Job cancelled",
	"delivered": "Job delivered",
}

func (f *PushFanout) HandleJobStatus(ctx context.Context, envelope eventbus.EventEnvelope) error {
	status := dataString(envelope, "new_status")
	title, ok := jobStatusTitles[status]
	if !ok {
		return nil
	}
	jobID := dataString(envelope, "job_id")
	preference := "jobCompletion"
	if status == "assigned" {
		preference = "jobAssignment"
	}
	return f.deliver(ctx, pushEvent{
		tenantID:    envelope.TenantID,
		eventID:     envelope.ID,
		actorID:     actorID(envelope),
		audience:    audienceOps,
		permission:  "tenant.dispatch.read",
		vehicleID:   dataString(envelope, "assigned_vehicle_id"),
		preference:  preference,
		coalesceKey: "job:" + jobID,
		message: domain.PushMessage{
			Title:    title,
			Body:     "A job is now " + status + ".",
			Kind:     domain.PushKindJob,
			ID:       jobID,
			Category: "jobs",
		},
	})
}

func (f *PushFanout) HandleJobOffer(ctx context.Context, envelope eventbus.EventEnvelope) error {
	jobID := dataString(envelope, "job_id")
	title, body := "New job offer", "A job has been offered to you."
	if strings.HasSuffix(envelope.Type, ".responded") || strings.HasSuffix(envelope.Subject, ".responded") {
		status := dataString(envelope, "status")
		title, body = "Job offer "+status, "Your job offer was "+status+"."
	}
	return f.deliver(ctx, pushEvent{
		tenantID:    envelope.TenantID,
		eventID:     envelope.ID,
		actorID:     actorID(envelope),
		audience:    audienceOps,
		permission:  "tenant.dispatch.read",
		preference:  "jobAssignment",
		coalesceKey: "job:" + jobID,
		message: domain.PushMessage{
			Title:    title,
			Body:     body,
			Kind:     domain.PushKindJobOffer,
			ID:       jobID,
			Category: "job_offers",
		},
	})
}

func (f *PushFanout) HandleActivity(ctx context.Context, envelope eventbus.EventEnvelope) error {
	if dataString(envelope, "action") != "whatsapp.message.received" {
		return nil
	}
	metadata, _ := envelope.Data["metadata"].(map[string]any)
	conversationID, _ := metadata["conversation_id"].(string)
	if conversationID == "" {
		return nil
	}
	body, _ := metadata["preview"].(string)
	if body == "" {
		body = dataString(envelope, "summary")
	}
	return f.deliver(ctx, pushEvent{
		tenantID:    envelope.TenantID,
		eventID:     envelope.ID,
		actorID:     actorID(envelope),
		audience:    audienceMessaging,
		permission:  "tenant.messaging.read",
		preference:  "pushAlerts",
		coalesceKey: "conversation:" + conversationID,
		message: domain.PushMessage{
			Title:    "New WhatsApp message",
			Body:     truncate(body, 140),
			Kind:     domain.PushKindConversation,
			ID:       conversationID,
			Category: "messages",
		},
	})
}

var ticketStatusLabels = map[string]string{
	"open":              "Open",
	"in_progress":       "In progress",
	"waiting_on_tenant": "Waiting on you",
	"escalated":         "Escalated",
	"resolved":          "Resolved",
	"closed":            "Closed",
}

func (f *PushFanout) HandleSupportTicket(ctx context.Context, envelope eventbus.EventEnvelope) error {
	reporter := dataString(envelope, "reporter_user_id")
	ticketID := dataString(envelope, "ticket_id")
	if reporter == "" || ticketID == "" {
		return nil
	}
	ref := dataString(envelope, "ticket_ref")
	if ref == "" {
		ref = "your ticket"
	}
	var title, body string
	switch eventSuffix(envelope) {
	case "replied":
		title, body = "Support replied", "Support replied to "+ref+"."
	case "status_changed":
		status := dataString(envelope, "status")
		label, ok := ticketStatusLabels[status]
		if !ok {
			label = humanize(status)
		}
		title, body = "Ticket updated", strings.ToUpper(ref[:1])+ref[1:]+" is now "+label+"."
	default:
		return nil
	}
	return f.deliver(ctx, pushEvent{
		tenantID:    envelope.TenantID,
		eventID:     envelope.ID,
		actorID:     actorID(envelope),
		audience:    audienceUser,
		userID:      reporter,
		preference:  "pushAlerts",
		coalesceKey: "ticket:" + ticketID,
		message: domain.PushMessage{
			Title:    title,
			Body:     body,
			Kind:     domain.PushKindTicket,
			ID:       ticketID,
			Category: "tickets",
		},
	})
}

func eventSuffix(envelope eventbus.EventEnvelope) string {
	name := envelope.Type
	if name == "" {
		name = envelope.Subject
	}
	return name[strings.LastIndex(name, ".")+1:]
}

// HandleDeviceInsights pushes the end-of-day tracker summary to the people who see the whole account.
func (f *PushFanout) HandleDeviceInsights(ctx context.Context, envelope eventbus.EventEnvelope) error {
	digestID := dataString(envelope, "digest_id")
	if digestID == "" {
		return nil
	}
	title := dataString(envelope, "title")
	if title == "" {
		title = "Today's device insights"
	}
	day := dataString(envelope, "day")
	link := dataString(envelope, "link")
	if link == "" && day != "" {
		link = "/device-insights?day=" + url.QueryEscape(day)
	}
	return f.deliver(ctx, pushEvent{
		tenantID:    envelope.TenantID,
		eventID:     envelope.ID,
		audience:    audienceAccount,
		permission:  "tenant.alerts.read",
		preference:  "deviceInsights",
		coalesceKey: "device-insights:" + day,
		message: domain.PushMessage{
			Title:    title,
			Body:     truncate(dataString(envelope, "body"), 140),
			Kind:     domain.PushKindDeviceDigest,
			ID:       digestID,
			Category: "device_insights",
			Link:     link,
		},
	})
}

// HandleDeviceNotice pushes the installation notices: a tracker first sending data, then going live on its vehicle.
func (f *PushFanout) HandleDeviceNotice(ctx context.Context, envelope eventbus.EventEnvelope) error {
	plate := dataString(envelope, "plate")
	if plate == "" {
		plate = "your vehicle"
	}
	event := pushEvent{
		tenantID:   envelope.TenantID,
		eventID:    envelope.ID,
		audience:   audienceMessaging,
		permission: "tenant.alerts.read",
	}
	if envelope.Type == "device.live" {
		vehicleID := dataString(envelope, "vehicle_id")
		if vehicleID == "" {
			return nil
		}
		event.audience, event.vehicleID, event.coalesceKey = audienceOps, vehicleID, "device-live:"+vehicleID
		event.message = domain.PushMessage{
			Title: "Your tracker on " + plate + " is live", Body: "It is connected and sending its location.",
			Kind: domain.PushKindVehicle, ID: vehicleID, Category: "devices",
		}
		return f.deliver(ctx, event)
	}
	deviceID := dataString(envelope, "device_id")
	if deviceID == "" {
		return nil
	}
	event.coalesceKey = "device-communicating:" + deviceID
	event.message = domain.PushMessage{
		Title: "Your tracker on " + plate + " is communicating", Body: "The installer is finishing the setup. We will tell you when it is live.",
		Kind: domain.PushKindDevice, ID: deviceID, Category: "devices",
	}
	return f.deliver(ctx, event)
}
