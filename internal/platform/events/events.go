package events

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Event is an envelope for an event that is stored in the outbox table.
type Event struct {
	ID          uuid.UUID       `json:"id"`           // unique: consumers skip IDs they've seen
	Type        string          `json:"type"`         // like "wallet.transfer.completed.v1"
	AggregateID uuid.UUID       `json:"aggregate_id"` // what it happened to, like a wallet
	OccurredAt  time.Time       `json:"occurred_at"`
	Data        json.RawMessage `json:"data"`
}

func New(typ string, aggregateID uuid.UUID, data any) (Event, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return Event{}, fmt.Errorf("event %s: %w", typ, err)
	}
	return Event{
		// Version 7 UUIDs are sortable by time, which is useful for replaying events in order.
		ID:          uuid.Must(uuid.NewV7()),
		Type:        typ,
		AggregateID: aggregateID,
		OccurredAt:  time.Now().UTC(),
		Data:        raw,
	}, nil
}
