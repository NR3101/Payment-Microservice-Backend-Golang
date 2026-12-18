package wallet

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/NR3101/payments/internal/platform/apperr"
	"github.com/NR3101/payments/internal/wallet/walletdb"
	"github.com/NR3101/payments/internal/wallet/walletevents"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type (
	Account        = walletdb.Account
	AccountBalance = walletdb.AccountBalance
	Entry          = walletdb.Entry
	NewAccount     = walletdb.CreateAccountParams
	Direction      = walletdb.EntryDirection
	Kind           = walletdb.AccountKind
)

const (
	Debit  = walletdb.EntryDirectionDebit
	Credit = walletdb.EntryDirectionCredit

	KindWallet = walletdb.AccountKindWallet
	KindSystem = walletdb.AccountKindSystem
)

var ErrAccountExists = fmt.Errorf("%w: account already exists", apperr.ErrConflict)

var ErrAccountNotFound = fmt.Errorf("account %w", apperr.ErrNotFound)

// Store provides methods to interact with the wallet database.
type Store struct {
	pool *pgxpool.Pool
	q    *walletdb.Queries
	tx   pgx.Tx
}

func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{
		pool: pool,
		q:    walletdb.New(pool),
	}
}

func (s *Store) WithTx(tx pgx.Tx) *Store {
	return &Store{
		pool: s.pool,
		q:    s.q.WithTx(tx),
		tx:   tx,
	}
}

// CreateAccount creates a new account in the database. It checks for unique constraints and returns an error if the account already exists. If the account is of kind "wallet", it also enqueues a "WalletCreated" event.
func (s *Store) CreateAccount(ctx context.Context, a NewAccount) (Account, error) {
	var acc Account
	err := s.inTx(ctx, func(q *walletdb.Queries) error {
		var err error
		acc, err = q.CreateAccount(ctx, a)
		if err != nil || acc.Kind != KindWallet {
			return err
		}

		return enqueue(ctx, q, walletevents.WalletCreated, acc.ID, eventWallet(acc))
	})
	if isUniqueViolation(err) {
		return Account{}, ErrAccountExists
	}
	if err != nil {
		return Account{}, fmt.Errorf("failed to create account: %w", err)
	}

	return acc, nil
}

// Account retrieves an account by its ID. It returns an error if the account is not found or if there is a database error.
func (s *Store) Account(ctx context.Context, id uuid.UUID) (Account, error) {
	acc, err := s.q.GetAccount(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Account{}, ErrAccountNotFound
		}
		return Account{}, fmt.Errorf("failed to get account %s: %w", id, err)
	}
	return acc, nil
}

// SystemAccount retrieves a system account by its name and currency. It returns an error if the account is not found or if there is a database error.
func (s *Store) SystemAccount(ctx context.Context, name, currency string) (Account, error) {
	acc, err := s.q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{
		Name:     name,
		Currency: currency,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Account{}, ErrAccountNotFound
		}
		return Account{}, fmt.Errorf("failed to get system account %s: %w", name, err)
	}
	return acc, nil
}

// Balance retrieves the balance of an account by its ID. It returns an error if the account is not found or if there is a database error.
func (s *Store) Balance(ctx context.Context, id uuid.UUID) (AccountBalance, error) {
	b, err := s.q.GetAccountBalance(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return AccountBalance{}, ErrAccountNotFound
		}
		return AccountBalance{}, fmt.Errorf("failed to get account balance %s: %w", id, err)
	}
	return b, nil
}

// Entries retrieves the entries of an account by its ID. It returns an error if the account is not found or if there is a database error.
func (s *Store) Entries(ctx context.Context, id uuid.UUID, before int64, limit int32) ([]Entry, error) {
	// If before is not provided, set it to the maximum int64 value to fetch the latest entries
	if before <= 0 {
		before = math.MaxInt64
	}

	entries, err := s.q.ListEntriesByAccount(ctx, walletdb.ListEntriesByAccountParams{
		AccountID: id,
		BeforeID:  before,
		PageSize:  limit,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to get account entries %s: %w", id, err)
	}
	return entries, nil
}

// isUniqueViolation checks if the given error is a unique constraint violation error from PostgreSQL.
func isUniqueViolation(err error) bool {
	pgErr, ok := errors.AsType[*pgconn.PgError](err)
	// unique violation error code
	return ok && pgErr.Code == "23505"
}
