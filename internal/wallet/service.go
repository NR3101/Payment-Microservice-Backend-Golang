package wallet

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"time"

	"github.com/NR3101/payments/internal/platform/apperr"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const SettlementAccount = "settlement"

// MaxAmount caps the maximum amount that can be deposited or transferred in a single transaction in minor currency units (e.g. cents for USD).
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
	user  *uuid.UUID // Owner ID for the user, used for authorization checks.
}

func NewService(store *Store) *Service {
	return &Service{store: store}
}

// WithTx returns a new Service instance that uses the provided database transaction.
func (s *Service) WithTx(tx pgx.Tx) *Service {
	return &Service{store: s.store.WithTx(tx), user: s.user}
}

// As returns a new Service instance that operates on behalf of the specified user. This is useful for performing actions that require user context, such as creating wallets or transferring funds.
func (s *Service) As(user uuid.UUID) *Service {
	return &Service{store: s.store, user: &user}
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
	if errors.Is(err, ErrAccountNotFound) || (err == nil && !s.sees(acc)) {
		return Account{}, ErrWalletNotFound
	}
	return acc, err
}

// sees checks if the service has visibility of the given account. It returns true if the account is a wallet and either the service has no user context or the account's owner matches the service's user.
func (s *Service) sees(acc Account) bool {
	if acc.Kind != KindWallet {
		return false
	}

	return s.user == nil || (acc.OwnerID != nil && *acc.OwnerID == *s.user)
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
	checkAmount(&v, amount.Amount)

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

// checkAmount validates the amount to ensure it is positive and does not exceed the maximum allowed amount. It adds validation errors to the provided ValidationError object if the checks fail.
func checkAmount(v *apperr.ValidationError, amount int64) {
	if amount <= 0 {
		v.Add("amount", "must be a positive value of minor currency units, like 1050 for $10.50")
	}
	if amount > MaxAmount {
		v.Add("amount", fmt.Sprintf("must be less than %d", MaxAmount))
	}
}

// Transfer represents a transfer of funds between two wallets, including the transaction ID, source and destination wallet IDs, the amount transferred, and the timestamp of the transfer.
type Transfer struct {
	TransactionID uuid.UUID
	From, To      uuid.UUID
	Amount        Money
	CreatedAt     time.Time
}

// Transfer transfers funds from one wallet to another. It validates the source and destination wallets, checks for sufficient funds, and creates a transaction that debits the source wallet and credits the destination wallet. If any validation fails or if there are insufficient funds, it returns an error.
func (s *Service) Transfer(ctx context.Context, fromID, toID string, amount Money) (Transfer, error) {
	var v apperr.ValidationError
	checkAmount(&v, amount.Amount)
	from, err := s.WalletField(ctx, &v, "from", fromID)
	if err != nil {
		return Transfer{}, err
	}
	// Money can go to anyone's wallet, so we don't use As or sees here. We just check that the wallet exists and is valid.
	to, err := (&Service{store: s.store}).WalletField(ctx, &v, "to", toID)
	if err != nil {
		return Transfer{}, err
	}

	if from.ID != uuid.Nil && to.ID != uuid.Nil {
		switch {
		case from.ID == to.ID:
			v.Add("to", "must be a different wallet")
		case from.Currency != to.Currency:
			v.Add("to", fmt.Sprintf("must be a wallet with the same currency: %s", from.Currency))
		case from.Currency != amount.Currency:
			v.Add("amount.currency", fmt.Sprintf("must match the wallets' currency: %s", from.Currency))
		}
	}
	if err := v.Err(); err != nil {
		return Transfer{}, err
	}

	tx, err := s.store.Transfer(ctx, from.ID, to.ID, amount.Amount, amount.Currency)
	if err != nil {
		return Transfer{}, err
	}
	return Transfer{
		TransactionID: tx.ID,
		From:          from.ID,
		To:            to.ID,
		Amount:        amount,
		CreatedAt:     tx.CreatedAt,
	}, nil
}

// WalletField validates a wallet ID provided as a string. It checks if the ID is a valid UUID and if the corresponding wallet exists. If the ID is invalid or the wallet is not found, it adds appropriate validation errors to the provided ValidationError object. It returns the Account object for the wallet if found, or an error if there was an issue during validation or retrieval.
func (s *Service) WalletField(ctx context.Context, v *apperr.ValidationError, field, id string) (Account, error) {
	wid, err := uuid.Parse(id)
	if err != nil {
		v.Add(field, "must be a valid UUID")
		return Account{}, nil
	}
	w, err := s.Wallet(ctx, wid)
	if err != nil {
		if errors.Is(err, ErrWalletNotFound) {
			v.Add(field, "wallet not found")
			return Account{}, nil
		}
		return Account{}, err
	}
	return w, err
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
