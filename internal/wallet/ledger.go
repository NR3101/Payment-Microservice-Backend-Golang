package wallet

import (
	"context"
	"fmt"

	"github.com/NR3101/payments/internal/platform/postgres"
	"github.com/NR3101/payments/internal/wallet/walletdb"
	"github.com/NR3101/payments/internal/wallet/walletevents"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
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

// inTx executes the provided function within a database transaction. It checks if the Store already has an active transaction (s.tx). If it does, it executes the function using the existing transaction. If not, it starts a new transaction and retries the function in case of transient errors.
func (s *Store) inTx(ctx context.Context, fn func(q *walletdb.Queries) error) error {
	if s.tx != nil {
		return fn(s.q)
	}
	return postgres.Retry(ctx, func() error {
		return s.tryTx(ctx, fn)
	})
}

// tryTx is a helper function to execute a function within a database transaction. It begins a transaction, executes the provided function, and commits or rolls back the transaction based on the outcome of the function.
func (s *Store) tryTx(ctx context.Context, fn func(q *walletdb.Queries) error) error {
	//tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})

	// We use ReadCommitted isolation level: very statement sees all the works that were committed before it began even work we just waited for. This is enough for our use case, and it avoids the serialization failures that can happen with Serializable isolation level.
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}

	defer tx.Rollback(ctx)

	if err := fn(s.q.WithTx(tx)); err != nil {
		return err
	}

	// Deferred constraints like our balance check are only checked at commit time.
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}

	return nil
}

// PostTransaction posts a new transaction with the provided details. It creates a transaction record and associated entries for each posting within a database transaction. If any part of the process fails, the entire transaction is rolled back to maintain data integrity.
func (s *Store) PostTransaction(ctx context.Context, nt NewTransaction) (Transaction, error) {
	var posted Transaction
	err := s.inTx(ctx, func(q *walletdb.Queries) error {
		var err error
		posted, err = insertTransaction(ctx, q, nt)
		return err
	})

	if err != nil {
		return Transaction{}, fmt.Errorf("failed to post transaction: %w", err)
	}

	return posted, nil
}

// Deposit deposits funds into a wallet from a settlement account. It retrieves the settlement account for the wallet's currency and creates a transaction that debits the settlement account and credits the wallet. If any part of the process fails, it returns an error.
func (s *Store) Deposit(ctx context.Context, settlement, w Account, amount int64) (Transaction, error) {
	var posted Transaction
	err := s.inTx(ctx, func(q *walletdb.Queries) error {
		var err error
		posted, err = insertTransaction(ctx, q, NewTransaction{
			Description: "deposit",
			Postings: []Posting{
				{AccountID: settlement.ID, Direction: Debit, Amount: amount, Currency: settlement.Currency},
				{AccountID: w.ID, Direction: Credit, Amount: amount, Currency: w.Currency},
			},
		})
		if err != nil {
			return err
		}
		// Enqueue an event for the deposit completion. This event will be published to the outbox table and later sent using relay.
		return enqueue(ctx, q, walletevents.DepositCompleted, w.ID, walletevents.Deposit{
			TransactionID: posted.ID,
			Wallet:        eventWallet(w),
			Amount:        amount,
		})
	})
	if err != nil {
		return Transaction{}, fmt.Errorf("deposit: %w", err)
	}
	return posted, nil
}

// insertTransaction inserts a new transaction and its associated entries into the database. It creates a transaction record with the provided description and then iterates over the postings to create corresponding entry records. The function returns the posted transaction with its entries or an error if any part of the insertion fails.
func insertTransaction(ctx context.Context, q *walletdb.Queries, nt NewTransaction) (Transaction, error) {
	journal, err := q.CreateTransaction(ctx, nt.Description)
	if err != nil {
		return Transaction{}, fmt.Errorf("insert transaction: %w", err)
	}
	posted := Transaction{Transaction: journal}
	for _, p := range nt.Postings {
		entry, err := q.CreateEntry(ctx, walletdb.CreateEntryParams{
			TransactionID: journal.ID,
			AccountID:     p.AccountID,
			Direction:     p.Direction,
			Amount:        p.Amount,
			Currency:      p.Currency,
		})
		if err != nil {
			return Transaction{}, fmt.Errorf("insert entry: %w", err)
		}
		posted.Entries = append(posted.Entries, entry)
	}
	return posted, nil
}
