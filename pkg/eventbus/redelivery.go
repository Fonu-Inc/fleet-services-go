package eventbus

import (
	"log/slog"
	"time"

	"github.com/nats-io/nats.go"
)

const maxDeliveries = 8

var redeliveryBackoff = []time.Duration{
	time.Second, 5 * time.Second, 30 * time.Second, 2 * time.Minute,
	5 * time.Minute, 15 * time.Minute, 30 * time.Minute,
}

type failedDelivery interface {
	Metadata() (*nats.MsgMetadata, error)
	NakWithDelay(delay time.Duration, opts ...nats.AckOpt) error
	Term(opts ...nats.AckOpt) error
}

func redeliveryDelay(delivered uint64) time.Duration {
	index := min(max(int(delivered)-1, 0), len(redeliveryBackoff)-1)
	return redeliveryBackoff[index]
}

// retryOrTerminate backs off between redeliveries and, after maxDeliveries,
// dead-letters the event and terminates it, so a poison event cannot loop hot.
// An event whose dead letter fails is kept for another try.
func retryOrTerminate(msg failedDelivery, log *slog.Logger, subject string, deadLetter func(attempts uint64) error) {
	meta, err := msg.Metadata()
	if err != nil {
		log.Warn("event_metadata_unreadable", "subject", subject, "error", err.Error())
		nak(msg, log, subject, redeliveryBackoff[0])
		return
	}
	if meta.NumDelivered < maxDeliveries {
		nak(msg, log, subject, redeliveryDelay(meta.NumDelivered))
		return
	}
	if deadLetter != nil {
		if err := deadLetter(meta.NumDelivered); err != nil {
			log.Error("event_dead_letter_failed", "subject", subject, "deliveries", meta.NumDelivered, "error", err.Error())
			nak(msg, log, subject, redeliveryBackoff[len(redeliveryBackoff)-1])
			return
		}
	}
	log.Error("event_abandoned", "subject", subject, "deliveries", meta.NumDelivered)
	if err := msg.Term(); err != nil {
		log.Error("event_term_failed", "subject", subject, "error", err.Error())
	}
}

func nak(msg failedDelivery, log *slog.Logger, subject string, delay time.Duration) {
	if err := msg.NakWithDelay(delay); err != nil {
		log.Warn("event_nak_failed", "subject", subject, "error", err.Error())
	}
}
