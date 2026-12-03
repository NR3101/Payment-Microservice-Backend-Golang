package wallet

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strconv"

	"github.com/NR3101/payments/internal/platform/apperr"
	"github.com/google/uuid"
)

const SettlementAccount = "settlement"

// MaxAmount 1 million dollars in cents, to avoid overflow in int64 when summing up transactions.
const MaxAmount = 100_000_000

var ErrWalletNotFound = fmt.Errorf("wallet %w", apperr.ErrNotFound)

// Money represents a monetary amount in a specific currency. The amount is expressed in minor currency units, like cents for USD.
type Money struct {
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
}

// Service provides wallet-related operations, like creating wallets, checking balances, and depositing funds.
type Service struct {
	store *Store
}

func NewService(store *Store) *Service {
	return &Service{store: store}
}

// currencyCode is a regex that matches a valid ISO 4217 currency code(e.g. USD, EUR, JPY).
var currencyCode = regexp.MustCompile("^[A-Z]{3}$")

// CreateWallet creates a new wallet for the given owner and currency. The wallet is a special type of account with a normal balance of credit. If the owner already has a wallet in that currency, it returns an error.
func (s *Service) CreateWallet(ctx context.Context, ownerID, currency string) (Account, error) {
	var v apperr.ValidationError
	owner, err := uuid.Parse(ownerID)
	if err != nil {
		v.Add("owner_id", "must be a valid UUID")
	}
	if !currencyCode.MatchString(currency) {
		v.Add("currency", "must be a valid ISO 4217 currency code")
	}
	if err := v.Err(); err != nil {
		return Account{}, err
	}

	_, err = s.store.SystemAccount(ctx, SettlementAccount, currency)
	if err != nil {
		if errors.Is(err, ErrAccountNotFound) {
			v.Add("currency", "unsupported currency")
			return Account{}, v.Err()
		}
		return Account{}, err
	}

	acc, err := s.store.CreateAccount(ctx, NewAccount{
		Kind:          KindWallet,
		OwnerID:       &owner,
		Name:          currency + " wallet",
		Currency:      currency,
		NormalBalance: Credit,
	})
	if err != nil {
		if errors.Is(err, ErrAccountExists) {
			return Account{}, fmt.Errorf("%w owner already has a %s wallet", apperr.ErrConflict, currency)
		}
		return Account{}, err
	}

	return acc, nil
}

// Wallet retrieves a wallet by its ID. If the account is not found or is not a wallet, it returns ErrWalletNotFound.
func (s *Service) Wallet(ctx context.Context, id uuid.UUID) (Account, error) {
	acc, err := s.store.Account(ctx, id)
	if err != nil {
		if errors.Is(err, ErrAccountNotFound) || (err == nil && acc.Kind != KindWallet) {
			return Account{}, ErrWalletNotFound
		}
		return Account{}, err
	}
	return acc, nil
}

// Balance retrieves the balance of a wallet by its ID. If the wallet is not found, it returns an error.
func (s *Service) Balance(ctx context.Context, id uuid.UUID) (AccountBalance, error) {
	if _, err := s.Wallet(ctx, id); err != nil {
		return AccountBalance{}, err
	}
	return s.store.Balance(ctx, id)
}

// Deposit deposits funds into a wallet. If the wallet is not found or the amount is invalid, it returns an error.
func (s *Service) Deposit(ctx context.Context, id uuid.UUID, amount Money) (Transaction, error) {
	var v apperr.ValidationError
	switch {
	case amount.Amount <= 0:
		v.Add("amount", "must be a positive value of minor currency units, like 1050 for $10.50")
	case amount.Amount > MaxAmount:
		v.Add("amount", fmt.Sprintf("must be less than %d", MaxAmount))
	}

	w, err := s.Wallet(ctx, id)
	if err != nil {
		return Transaction{}, err
	}
	if w.Currency != amount.Currency {
		v.Add("currency", fmt.Sprintf("must match the wallet's currency: %s", w.Currency))
	}
	if err := v.Err(); err != nil {
		return Transaction{}, err
	}

	settlement, err := s.store.SystemAccount(ctx, SettlementAccount, amount.Currency)
	if err != nil {
		// %v not %w because a missing settlement account is our fault, not the caller's, so we sent 500 instead of 404.
		return Transaction{}, fmt.Errorf("settlement account for %s: %v", w.Currency, err)
	}

	return s.store.PostTransaction(ctx, NewTransaction{
		Description: "deposit",
		Postings: []Posting{
			{AccountID: settlement.ID, Direction: Debit, Amount: amount.Amount, Currency: amount.Currency},
			{AccountID: w.ID, Direction: Credit, Amount: amount.Amount, Currency: amount.Currency},
		},
	})
}

const (
	DefaultPageSize = 20
	MaxPageSize     = 100
)

// EntryPage represents a paginated list of entries for an account, along with a cursor for fetching the next page.
type EntryPage struct {
	Entries    []Entry
	NextCursor string
}

// Entries retrieves a paginated list of entries for a wallet. It accepts a cursor for pagination and a limit for the number of entries to return. If the wallet is not found or if there is a database error, it returns an error.
func (s *Service) Entries(ctx context.Context, walletID uuid.UUID, cursor string, limit int) (EntryPage, error) {
	var v apperr.ValidationError
	if limit < 1 || limit > MaxPageSize {
		v.Add("limit", fmt.Sprintf("must be between 1 and %d", MaxPageSize))
	}
	before, err := decodeCursor(cursor)
	if err != nil {
		v.Add("cursor", "invalid cursor")
	}
	if err := v.Err(); err != nil {
		return EntryPage{}, err
	}
	if _, err := s.Wallet(ctx, walletID); err != nil {
		return EntryPage{}, err
	}

	// Fetch one more entry than the limit to determine if there is a next page so we don't have to make a separate query to count the total number of entries.
	entries, err := s.store.Entries(ctx, walletID, before, int32(limit+1))
	if err != nil {
		return EntryPage{}, err
	}
	page := EntryPage{Entries: entries}
	if len(page.Entries) > limit {
		page.Entries = entries[:limit]
		page.NextCursor = encodeCursor(entries[limit-1].ID)
	}
	return page, nil
}

// encodeCursor encodes an int64 ID into a base64 string to be used as a cursor for pagination.
func encodeCursor(id int64) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(id, 10)))
}

// decodeCursor decodes a base64 string cursor into an int64 ID.
func decodeCursor(cursor string) (int64, error) {
	if cursor == "" {
		return 0, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(string(b), 10, 64)
}
