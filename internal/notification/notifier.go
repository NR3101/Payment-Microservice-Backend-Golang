package notification

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/NR3101/payments/internal/platform/events"
	"github.com/google/uuid"
)

// Notifier turns events into messages and sends each one once to users.
type Notifier struct {
	store       *Store
	users       Users
	sender      Sender
	logger      *slog.Logger
	MaxAttempts int           // max attempts to send a message before recording it as a dead letter.
	Backoff     time.Duration // the first retry's delay
}

func NewNotifier(store *Store, users Users, sender Sender, logger *slog.Logger) *Notifier {
	return &Notifier{store: store, users: users, sender: sender, logger: logger,
		MaxAttempts: 5, Backoff: time.Second}
}

// Notify sends the message an event deserves unless it was sent before. It's idempotent: if it's called for the same event twice, it sends the message once.
func (n *Notifier) Notify(ctx context.Context, evt events.Event) error {
	m, ok, err := compose(evt)
	if err != nil || !ok {
		return err
	}
	if m.To, err = n.users.Email(ctx, m.UserID); err != nil {
		return err
	}
	sent, err := n.store.Deliver(ctx, m, func() error { return n.sender.Send(ctx, m) })
	if err != nil {
		return err
	}
	// Duplicate is not an error: if we already sent the message, we don't send it again.
	if !sent {
		n.logger.InfoContext(ctx, "already sent, skipping", "type", evt.Type)
		return nil
	}
	n.logger.InfoContext(ctx, "notification sent", "type", evt.Type, "to", m.To)
	return nil
}

// process decodes data into an event and calls Notify. It returns a PermanentError if the event can't be decoded or has no ID.
func (n *Notifier) process(ctx context.Context, data []byte) error {
	var evt events.Event
	if err := json.Unmarshal(data, &evt); err != nil {
		return Permanent(fmt.Errorf("decode event: %w", err))
	}
	if evt.ID == uuid.Nil {
		return Permanent(fmt.Errorf("event %q has no ID", evt.Type))
	}
	return n.Notify(ctx, evt)
}
