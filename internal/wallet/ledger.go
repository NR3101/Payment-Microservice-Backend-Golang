package wallet

import (
	"context"
	"fmt"

	"github.com/NR3101/payments/internal/wallet/walletdb"
	"github.com/google/uuid"
)

type Posting struct {
	AccountID uuid.UUID
	Direction Direction
	Amount    int64
	Currency  string
}

type NewTransaction struct {
	Description string
	Postings    []Posting
}

type Transaction struct {
	walletdb.Transaction
	Entries []Entry `json:"entries"`
}

// Helper function to execute a function within a database transaction. It begins a transaction, executes the provided function, and commits or rolls back the transaction based on the outcome of the function.
func (s *Store) inTx(ctx context.Context, fn func(q *walletdb.Queries) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("transaction begin: %w", err)
	}

	defer tx.Rollback(ctx)

	if err := fn(s.q.WithTx(tx)); err != nil {
		return fmt.Errorf("transaction function: %w", err)
	}

	// Deferred constraints like our balance check are only checked at commit time.
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("transaction commit: %w", err)
	}

	return nil
}

// PostTransaction posts a new transaction with the provided details. It creates a transaction record and associated entries for each posting within a database transaction. If any part of the process fails, the entire transaction is rolled back to maintain data integrity.
func (s *Store) PostTransaction(ctx context.Context, nt NewTransaction) (Transaction, error) {
	var posted Transaction
	err := s.inTx(ctx, func(q *walletdb.Queries) error {
		journal, err := q.CreateTransaction(ctx, nt.Description)
		if err != nil {
			return fmt.Errorf("failed to create transaction: %w", err)
		}

		posted.Transaction = journal

		for _, p := range nt.Postings {
			entry, err := q.CreateEntry(ctx, walletdb.CreateEntryParams{
				TransactionID: journal.ID,
				AccountID:     p.AccountID,
				Direction:     p.Direction,
				Amount:        p.Amount,
				Currency:      p.Currency,
			})
			if err != nil {
				return fmt.Errorf("failed to create entry for account %s: %w", p.AccountID, err)
			}
			posted.Entries = append(posted.Entries, entry)
		}

		return nil
	})

	if err != nil {
		return Transaction{}, fmt.Errorf("failed to post transaction: %w", err)
	}

	return posted, nil
}
