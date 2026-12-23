package transfer

import (
	"errors"
	"fmt"
	"time"

	"github.com/NR3101/payments/internal/platform/apperr"
	"github.com/NR3101/payments/internal/transfer/transferdb"
	"github.com/google/uuid"
)

// Transfer represents money moving b/w 2 wallets. It is a saga: it can be in different states, and each state has its own rules for what can happen next.
type Transfer struct {
	ID            uuid.UUID `json:"id"`
	UserID        uuid.UUID `json:"-"` // not included in JSON output
	From          uuid.UUID `json:"from"`
	To            uuid.UUID `json:"to"`
	Amount        int64     `json:"amount"`
	Currency      string    `json:"currency"`
	State         State     `json:"state"`
	FailureReason string    `json:"failure_reason,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`

	attempts int32 // tries of the current step
	version  int32 // the row's version for optimistic locking as we read it
}

func fromRow(r transferdb.Transfer) Transfer {
	return Transfer{
		ID: r.ID, UserID: r.UserID, From: r.FromWalletID, To: r.ToWalletID,
		Amount: r.Amount, Currency: r.Currency,
		State: State(r.State), FailureReason: r.FailureReason,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		attempts: r.Attempts, version: r.Version,
	}
}

// NewTransfer is the type used to create a new transfer in the database.
type NewTransfer = transferdb.CreateTransferParams

var (
	ErrTransferNotFound = fmt.Errorf("transfer %w", apperr.ErrNotFound)
	ErrStale            = errors.New("transfer changed since it was read")
)
