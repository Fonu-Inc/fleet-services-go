package eventbus

import (
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/nats-io/nats.go"
)

const (
	legacyMainSubject               = "tm.*.>"
	NotificationSubjects            = "tm.*.notification.>"
	DefaultNotificationStreamBytes  = 512 << 20
	notificationSubjectPrefixLength = 3
)

// mainStreamDomains replaces tm.*.> after the notification split; keep it in step with nats.conf.
var mainStreamDomains = []string{
	"access", "activity", "alert", "compliance", "device", "dlq", "driver",
	"fleet", "job", "mailbox", "message", "messaging", "report", "settings",
	"sim", "spending", "support_ticket", "tenant", "tracking", "vehicle",
	"wallet", "waybill",
}

type NotificationStream struct {
	Name     string
	Replicas int
	MaxBytes int64
}

func WithNotificationStream(stream NotificationStream) Option {
	return func(b *natsEventBus) {
		if stream.Name == "" {
			return
		}
		stream.Name = sanitizeJetStreamName(stream.Name)
		if stream.Replicas < 1 {
			stream.Replicas = 1
		}
		if stream.MaxBytes <= 0 {
			stream.MaxBytes = DefaultNotificationStreamBytes
		}
		b.notification = stream
	}
}

func splitMainSubjects(current []string) []string {
	set := map[string]struct{}{}
	for _, domain := range mainStreamDomains {
		set["tm.*."+domain+".>"] = struct{}{}
	}
	// Keep what a newer release added, so mixed versions never shrink the list.
	for _, subject := range current {
		if subject != legacyMainSubject && !overlapsNotifications(subject) {
			set[subject] = struct{}{}
		}
	}
	subjects := make([]string, 0, len(set))
	for subject := range set {
		subjects = append(subjects, subject)
	}
	sort.Strings(subjects)
	return subjects
}

func isSplit(subjects []string) bool {
	if len(subjects) == 0 {
		return false
	}
	for _, subject := range subjects {
		if subject == legacyMainSubject {
			return false
		}
	}
	return true
}

func overlapsNotifications(subject string) bool {
	tokens := strings.Split(subject, ".")
	if len(tokens) < notificationSubjectPrefixLength {
		return tokens[len(tokens)-1] == ">"
	}
	return tokens[2] == "notification" || tokens[2] == "*" || tokens[2] == ">"
}

func IsNotificationSubject(subject string) bool {
	tokens := strings.Split(subject, ".")
	return len(tokens) >= 4 && tokens[0] == "tm" && tokens[2] == "notification"
}

func buildNotificationStreamConfig(stream NotificationStream) *nats.StreamConfig {
	// WorkQueue keeps unsent work while no consumer exists; DiscardNew makes a
	// full stream refuse the publish instead of dropping the oldest unsent message.
	return &nats.StreamConfig{
		Name:      stream.Name,
		Subjects:  []string{NotificationSubjects},
		Storage:   nats.FileStorage,
		Retention: nats.WorkQueuePolicy,
		Discard:   nats.DiscardNew,
		MaxAge:    7 * 24 * time.Hour,
		MaxBytes:  stream.MaxBytes,
		Replicas:  stream.Replicas,
	}
}

var (
	invalidJetStreamNameChars    = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)
	repeatedUnderscores          = regexp.MustCompile(`_+`)
	leadingOrTrailingUnderscores = regexp.MustCompile(`^_+|_+$`)
)

func sanitizeJetStreamName(streamName string) string {
	normalized := invalidJetStreamNameChars.ReplaceAllString(streamName, "_")
	normalized = repeatedUnderscores.ReplaceAllString(normalized, "_")
	normalized = leadingOrTrailingUnderscores.ReplaceAllString(normalized, "")
	if normalized == "" {
		return "truckmoov_events"
	}
	return normalized
}

// Replicas stays at 1: asking for R3 before the cluster forms would fail every service's start-up.
func buildStreamConfig(streamName string, subjects []string) *nats.StreamConfig {
	return &nats.StreamConfig{
		Name:              streamName,
		Subjects:          subjects,
		Storage:           nats.FileStorage,
		Retention:         nats.LimitsPolicy,
		Discard:           nats.DiscardOld,
		MaxAge:            7 * 24 * time.Hour,
		MaxBytes:          1 << 30,
		MaxMsgsPerSubject: 100_000,
	}
}

type streamManager interface {
	StreamInfo(stream string, opts ...nats.JSOpt) (*nats.StreamInfo, error)
	AddStream(cfg *nats.StreamConfig, opts ...nats.JSOpt) (*nats.StreamInfo, error)
	UpdateStream(cfg *nats.StreamConfig, opts ...nats.JSOpt) (*nats.StreamInfo, error)
}

func ensureMainStream(js streamManager, name string) (bool, error) {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		info, infoErr := js.StreamInfo(name)
		if infoErr != nil {
			if _, err := js.AddStream(buildStreamConfig(name, []string{legacyMainSubject})); err == nil {
				return false, nil
			}
			if _, err := js.AddStream(buildStreamConfig(name, splitMainSubjects(nil))); err != nil {
				lastErr = fmt.Errorf("add stream %q: %w", name, err)
				continue
			}
			return true, nil
		}
		split := isSplit(info.Config.Subjects)
		subjects := []string{legacyMainSubject}
		if split {
			subjects = splitMainSubjects(info.Config.Subjects)
		}
		if _, err := js.UpdateStream(buildStreamConfig(name, subjects)); err != nil {
			// The notification service may have split the stream in between; read again once.
			lastErr = fmt.Errorf("update stream %q: %w", name, err)
			continue
		}
		return split, nil
	}
	return false, lastErr
}

// ensureNotificationStream never fails start-up: on failure notifications stay on the main stream.
func ensureNotificationStream(js streamManager, mainName string, mainSplit bool, stream NotificationStream, log *slog.Logger) bool {
	cfg := buildNotificationStreamConfig(stream)
	if mainSplit {
		if _, err := js.StreamInfo(cfg.Name); err == nil {
			if _, err := js.UpdateStream(cfg); err != nil {
				log.Error("notification_stream_update_failed", "stream", cfg.Name, "replicas", cfg.Replicas, "error", err.Error())
			}
			return true
		}
	} else {
		mainInfo, err := js.StreamInfo(mainName)
		if err != nil {
			log.Error("notification_stream_migration_skipped", "error", err.Error())
			return false
		}
		if _, err := js.UpdateStream(buildStreamConfig(mainName, splitMainSubjects(mainInfo.Config.Subjects))); err != nil {
			log.Error("notification_stream_migration_failed", "step", "split_main", "error", err.Error())
			return false
		}
	}
	if _, err := js.AddStream(cfg); err != nil {
		log.Error("notification_stream_create_failed", "stream", cfg.Name, "replicas", cfg.Replicas, "error", err.Error())
		if _, revertErr := js.UpdateStream(buildStreamConfig(mainName, []string{legacyMainSubject})); revertErr != nil {
			log.Error("notification_stream_revert_failed", "error", revertErr.Error())
		}
		return false
	}
	log.Info("notification_stream_ready", "stream", cfg.Name, "replicas", cfg.Replicas, "migrated", !mainSplit)
	return true
}

type multiSubscription []Subscription

func (m multiSubscription) Unsubscribe() error {
	var errs []error
	for _, sub := range m {
		if err := sub.Unsubscribe(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
