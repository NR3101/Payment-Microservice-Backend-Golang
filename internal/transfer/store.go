package transfer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/NR3101/payments/internal/platform/events"
	"github.com/NR3101/payments/internal/transfer/transferdb"
	"github.com/NR3101/payments/internal/transfer/transferevents"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store keeps transfers, their history and events.
type Store struct {
	pool *pgxpool.Pool
	q    *transferdb.Queries
}

func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool, q: transferdb.New(pool)}
}

// Create creates a new transfer in the database. If a transfer with the same idempotency key already exists, it returns that transfer instead of creating a new one.
func (s *Store) Create(ctx context.Context, nt NewTransfer) (Transfer, bool, error) {
	row, err := s.q.CreateTransfer(ctx, nt)
	if err == nil {
		return fromRow(row), true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return Transfer{}, false, fmt.Errorf("create transfer: %w", err)
	}
	row, err = s.q.GetTransferByKey(ctx, transferdb.GetTransferByKeyParams{
		UserID:         nt.UserID,
		IdempotencyKey: nt.IdempotencyKey,
	})
	if err != nil {
		return Transfer{}, false, fmt.Errorf("get transfer by key: %w", err)
	}
	return fromRow(row), false, nil
}

// Get retrieves a transfer by its ID.
func (s *Store) Get(ctx context.Context, id uuid.UUID) (Transfer, error) {
	row, err := s.q.GetTransfer(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Transfer{}, ErrTransferNotFound
		}
		return Transfer{}, fmt.Errorf("get transfer %s: %w", id, err)
	}
	return fromRow(row), nil
}

// Claim retrieves a batch of transfers that are ready to be processed, marking them as claimed for a specified lease duration. It returns the claimed transfers.
func (s *Store) Claim(ctx context.Context, n int, lease time.Duration) ([]Transfer, error) {
	rows, err := s.q.ClaimTransfers(ctx, transferdb.ClaimTransfersParams{
		LeaseUntil: time.Now().Add(lease),
		BatchSize:  int32(n),
	})
	if err != nil {
		return nil, fmt.Errorf("claim transfers: %w", err)
	}
	claimed := make([]Transfer, len(rows))
	for i, r := range rows {
		claimed[i] = fromRow(r)
	}
	return claimed, nil
}

// Step is one try of a saga step saved in the history.
type Step struct {
	Name    string // hold, capture or release
	Outcome string // succeeded, rejected or failed
	Detail  string // why it was rejected or failed(the error message)
}

// Advance transitions a transfer to the next state, recording the step in the history. If the next state is final, it also enqueues an event for the transfer.
func (s *Store) Advance(ctx context.Context, t Transfer, next State, step Step) (Transfer, error) {
	if !t.State.CanBecome(next) {
		return Transfer{}, fmt.Errorf("transfer %s: %s can't become %s", t.ID, t.State, next)
	}
	var moved Transfer
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		row, err := q.AdvanceTransfer(ctx, transferdb.AdvanceTransferParams{
			ID:            t.ID,
			State:         string(t.State),
			Version:       t.version,
			NextState:     string(next),
			FailureReason: t.FailureReason,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrStale
		}
		if err != nil {
			return err
		}
		moved = fromRow(row)
		if err := insertStep(ctx, q, t.ID, step); err != nil {
			return err
		}
		if !next.Final() {
			return nil
		}
		return enqueue(ctx, q, moved)
	})
	if err != nil {
		return Transfer{}, fmt.Errorf("advance transfer %s: %w", t.ID, err)
	}
	return moved, nil
}

// Retry schedules a retry for the current step of a transfer, setting the next attempt time. It ensures that the transfer has not changed since it was read.
func (s *Store) Retry(ctx context.Context, t Transfer, step Step, retryAt time.Time) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := s.q.WithTx(tx)
		n, err := q.RetryTransfer(ctx, transferdb.RetryTransferParams{
			ID:      t.ID,
			Version: t.version,
			RetryAt: retryAt,
		})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrStale
		}
		return insertStep(ctx, q, t.ID, step)
	})
	if err != nil {
		return fmt.Errorf("retry transfer %s: %w", t.ID, err)
	}
	return nil
}

// insertStep records a step in the transfer's history.
func insertStep(ctx context.Context, q *transferdb.Queries, id uuid.UUID, step Step) error {
	return q.InsertStep(ctx, transferdb.InsertStepParams{
		TransferID: id,
		Step:       step.Name,
		Outcome:    step.Outcome,
		Detail:     step.Detail,
	})
}

// enqueue creates an event for a transfer that has reached a final state and inserts it into the outbox for later publishing.
func enqueue(ctx context.Context, q *transferdb.Queries, t Transfer) error {
	typ := transferevents.Failed
	if t.State == Completed {
		typ = transferevents.Completed
	}
	evt, err := events.New(typ, t.ID, transferevents.Transfer{
		ID:            t.ID,
		UserID:        t.UserID,
		FromWalletID:  t.From,
		ToWalletID:    t.To,
		Amount:        t.Amount,
		Currency:      t.Currency,
		State:         string(t.State),
		FailureReason: t.FailureReason,
	})
	if err != nil {
		return err
	}
	payload, err := json.Marshal(evt)
	if err != nil {
		return fmt.Errorf("encode event %s: %w", typ, err)
	}
	return q.InsertOutboxEvent(ctx, transferdb.InsertOutboxEventParams{
		EventID: evt.ID,
		Subject: transferevents.Subject(typ),
		Payload: payload,
	})
}
