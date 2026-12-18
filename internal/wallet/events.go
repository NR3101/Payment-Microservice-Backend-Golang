package wallet

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/NR3101/payments/internal/platform/events"
	"github.com/NR3101/payments/internal/wallet/walletdb"
	"github.com/NR3101/payments/internal/wallet/walletevents"
	"github.com/google/uuid"
)

// enqueue creates a new event and inserts it into the outbox table. It must be called within the same transaction that made the event happen. It exists iff that transaction is committed.
func enqueue(ctx context.Context, q *walletdb.Queries, typ string, aggregateID uuid.UUID, data any) error {
	evt, err := events.New(typ, aggregateID, data)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(evt)
	if err != nil {
		return fmt.Errorf("encode event %s: %w", typ, err)
	}
	err = q.InsertOutboxEvent(ctx, walletdb.InsertOutboxEventParams{
		EventID: evt.ID,
		Subject: walletevents.Subject(typ),
		Payload: payload,
	})
	if err != nil {
		return fmt.Errorf("insert event %s: %w", typ, err)
	}
	return nil
}

// eventWallet converts an Account to a Wallet event type. It is used to create events related to wallets, such as wallet creation or updates.
func eventWallet(acc Account) walletevents.Wallet {
	w := walletevents.Wallet{ID: acc.ID, Currency: acc.Currency}
	if acc.OwnerID != nil {
		w.OwnerID = *acc.OwnerID
	}
	return w
}
