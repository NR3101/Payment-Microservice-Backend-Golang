package wallet

import (
	"bytes"
	"context"
	"fmt"

	"github.com/NR3101/payments/internal/platform/apperr"
	"github.com/NR3101/payments/internal/wallet/walletdb"
	"github.com/google/uuid"
)

var ErrInsufficientFunds = apperr.NewRule("insufficient_funds", "insufficient funds")

// Transfer transfers funds from one wallet to another. It checks the balance of the source wallet and ensures that it has sufficient funds before creating a transaction that debits the source wallet and credits the destination wallet. If any part of the process fails, it returns an error.
func (s *Store) Transfer(ctx context.Context, from, to uuid.UUID, amount int64, currency string) (Transaction, error) {
	var posted Transaction
	err := s.inTx(ctx, func(q *walletdb.Queries) error {
		// Lock both accounts to prevent concurrent modifications. Any transfer involving these accounts will wait here so that the balance check and transaction creation are atomic.Evry transfer locks the lower id first so 2 concurrent transfers can never each hold a lock on one account and wait for the other: to prevent deadlocks.
		first, second := from, to
		if bytes.Compare(first[:], second[:]) > 0 {
			first, second = to, from
		}
		for _, id := range []uuid.UUID{first, second} {
			if _, err := q.LockAccount(ctx, id); err != nil {
				return fmt.Errorf("lock account %s: %w", id, err)
			}
		}

		b, err := q.GetAccountBalance(ctx, from)
		if err != nil {
			return fmt.Errorf("get balance %s: %w", from, err)
		}
		if b.Balance < amount {
			return fmt.Errorf("wallet %s: %w", from, ErrInsufficientFunds)
		}

		posted, err = insertTransaction(ctx, q, NewTransaction{
			Description: "transfer",
			Postings: []Posting{
				{AccountID: from, Direction: Debit, Amount: amount, Currency: currency},
				{AccountID: to, Direction: Credit, Amount: amount, Currency: currency},
			},
		})
		return err
	})
	if err != nil {
		return Transaction{}, fmt.Errorf("transfer: %w", err)
	}
	return posted, nil
}
