// Package notification tells users what happened to their money.It reacts to events other services publish nobody calls it directly.
package notification

import (
	"encoding/json"
	"fmt"

	"github.com/NR3101/payments/internal/platform/events"
	"github.com/NR3101/payments/internal/transfer/transferevents"
	"github.com/NR3101/payments/internal/wallet/walletevents"
	"github.com/google/uuid"
)

// Message represents an email to be sent to a user.
type Message struct {
	EventID uuid.UUID
	UserID  uuid.UUID
	To      string
	Subject string
	Body    string
}

// PermanentError is an error that won't go away even if the message is retried like an event that doesn't decode.
type PermanentError struct {
	Err error
}

func (e *PermanentError) Error() string { return e.Err.Error() }
func (e *PermanentError) Unwrap() error { return e.Err }

// Permanent wraps an error in a PermanentError so that it won't be retried.
func Permanent(err error) error {
	return &PermanentError{Err: err}
}

// compose creates a Message that a event deserves. It returns false for events we don't tell anyone about.
func compose(evt events.Event) (Message, bool, error) {
	m := Message{EventID: evt.ID}
	switch evt.Type {
	case transferevents.Completed, transferevents.Failed:
		var t transferevents.Transfer
		if err := json.Unmarshal(evt.Data, &t); err != nil {
			return m, false, Permanent(fmt.Errorf("decode %s: %w", evt.Type, err))
		}
		m.UserID = t.UserID
		if evt.Type == transferevents.Completed {
			m.Subject = "You sent " + money(t.Amount, t.Currency)
			m.Body = "Your transfer went through. Transfer ID: " + t.ID.String()
		} else {
			m.Subject = "Your transfer of " + money(t.Amount, t.Currency) + " didn't go through"
			m.Body = "Reason: " + t.FailureReason + ". Nothing left your wallet."
		}
	case walletevents.TransferCompleted:
		var t walletevents.Transfer
		if err := json.Unmarshal(evt.Data, &t); err != nil {
			return m, false, Permanent(fmt.Errorf("decode %s: %w", evt.Type, err))
		}
		m.UserID = t.To.OwnerID
		m.Subject = "You received " + money(t.Amount, t.To.Currency)
		m.Body = "It's in your wallet now, ready to spend."
	default:
		// We don't send messages for other events, like wallet creation or transfer initiation.
		return m, false, nil
	}
	return m, true, nil
}

// money formats minor units of money into a human-readable string. For example, 1234 USD becomes "12.34 USD" and 1234 JPY becomes "1234 JPY".
func money(amount int64, currency string) string {
	if currency == "JPY" {
		return fmt.Sprintf("%d JPY", amount)
	}
	return fmt.Sprintf("%d.%02d %s", amount/100, amount%100, currency)
}
