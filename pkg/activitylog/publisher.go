package activitylog

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"maps"
	"time"

	"github.com/truckmoov/services-go/pkg/eventbus"
)

type PublishCommand struct {
	TenantID   string
	Service    string
	Action     string
	EntityType string
	EntityID   string
	Summary    string
	ActorID    string
	ActorRole  string
	Metadata   map[string]any
	OccurredAt time.Time
}

type Publisher struct {
	bus eventbus.EventBus
}

func NewPublisher(bus eventbus.EventBus) *Publisher {
	return &Publisher{bus: bus}
}

func (p *Publisher) Publish(ctx context.Context, command PublishCommand) error {
	occurredAt := command.OccurredAt
	if occurredAt.IsZero() {
		occurredAt = time.Now().UTC()
	}
	metadata := maps.Clone(command.Metadata)
	if metadata == nil {
		metadata = map[string]any{}
	}

	envelope := eventbus.EventEnvelope{
		ID:         newEventID(),
		Type:       "activity.logged",
		Version:    1,
		OccurredAt: occurredAt,
		TenantID:   command.TenantID,
		Actor:      actor(command.ActorID, command.ActorRole),
		Data: map[string]any{
			"service":     command.Service,
			"action":      command.Action,
			"entity_type": command.EntityType,
			"entity_id":   command.EntityID,
			"summary":     command.Summary,
			"metadata":    metadata,
		},
	}
	return p.bus.Publish(ctx, "tm."+command.TenantID+".activity.logged", envelope)
}

func actor(id, role string) map[string]any {
	if id == "" && role == "" {
		return nil
	}
	actor := map[string]any{}
	if id != "" {
		actor["id"] = id
	}
	if role != "" {
		actor["role"] = role
	}
	return actor
}

func newEventID() string {
	buffer := make([]byte, 8)
	_, _ = rand.Read(buffer) // never fails since Go 1.24
	return "activity-" + hex.EncodeToString(buffer)
}
