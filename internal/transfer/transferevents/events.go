package transferevents

import (
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go/jetstream"
)

// Stream is the name of the event stream for transfer events.
const Stream = "TRANSFER"

// Event types for transfer events.
const (
	Completed = "transfer.completed.v1"
	Failed    = "transfer.failed.v1" // either refused or reversed
)

// Subject is where events of type t are published.
func Subject(t string) string {
	return "transfer.events." + strings.TrimPrefix(t, "transfer.")
}

// StreamConfig returns the configuration for the transfer events stream in JetStream.
func StreamConfig(replicas int) jetstream.StreamConfig {
	return jetstream.StreamConfig{
		Name:       Stream,
		Subjects:   []string{"transfer.events.>"},
		Storage:    jetstream.FileStorage,
		Replicas:   replicas,
		MaxAge:     30 * 24 * time.Hour,
		Duplicates: 10 * time.Minute,
	}
}

// Transfer represents the data structure for a transfer event.
type Transfer struct {
	ID            uuid.UUID `json:"id"`
	UserID        uuid.UUID `json:"user_id"`
	FromWalletID  uuid.UUID `json:"from_wallet_id"`
	ToWalletID    uuid.UUID `json:"to_wallet_id"`
	Amount        int64     `json:"amount"`
	Currency      string    `json:"currency"`
	State         string    `json:"state"`
	FailureReason string    `json:"failure_reason,omitempty"`
}
