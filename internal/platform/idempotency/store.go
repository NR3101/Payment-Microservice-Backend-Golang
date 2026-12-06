package idempotency

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/NR3101/payments/internal/platform/postgres"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

const (
	// TTL is how long we remember a key for.
	TTL = 24 * time.Hour
	// Lease is how long we allow a request to be in progress before we consider it expired.
	lease = 1 * time.Minute
)

// Store is a storage backend for idempotency keys with optional caching support.
type Store struct {
	pool  *pgxpool.Pool
	cache *redis.Client // nil means no cache
}

func NewStore(pool *pgxpool.Pool, cache *redis.Client) *Store {
	return &Store{pool: pool, cache: cache}
}

// Run executes the provided work function within the context of an idempotent request. It first attempts to claim the idempotency key, and if successful, it runs the work function within a database transaction. If the work function completes successfully, it updates the status of the idempotency key to "completed" and stores the response code and body. If the key is already claimed or if there are any errors during execution, it returns the existing response or an appropriate error indicating that the request is still in progress or that the key has been refused.
func (s *Store) Run(ctx context.Context, k Key, work func(tg pgx.Tx) (Response, error)) (Response, error) {
	if res, err := s.cached(ctx, k); res.Replayed || err != nil {
		return res, err
	}

	res, err := s.claim(ctx, k)
	switch {
	case err != nil:
		return Response{}, err
	case res.Replayed:
		s.remember(ctx, k, res)
		return res, nil
	}

	err = postgres.Retry(ctx, func() error {
		var err error
		res, err = s.attempt(ctx, k, work)
		return err
	})
	if err != nil {
		s.release(ctx, k)
		return Response{}, err
	}

	s.remember(ctx, k, res)
	return res, nil
}

// Claim attempts to claim the provided idempotency key. If the key is already claimed, it returns the existing response or an error indicating that the request is still in progress. If the key is successfully claimed, it returns an empty Response and no error. The function uses a database transaction to ensure atomicity and consistency when claiming keys.
func (s *Store) claim(ctx context.Context, k Key) (Response, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Response{}, fmt.Errorf("claim key: %w", err)
	}
	defer tx.Rollback(ctx)

	tag, err := tx.Exec(ctx, `
		INSERT INTO idempotency_keys (scope, key, fingerprint, expires_at)
		VALUES ($1, $2, $3, now() + $4::interval)
		ON CONFLICT (scope, key) DO NOTHING`,
		k.Scope, k.Value, k.Fingerprint, TTL)
	if err != nil {
		return Response{}, fmt.Errorf("claim key: %w", err)
	}
	if tag.RowsAffected() == 0 {
		if res, err := s.existing(ctx, tx, k); res.Replayed || err != nil {
			return res, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return Response{}, fmt.Errorf("claim key: %w", err)
	}
	return Response{}, nil
}

// existing checks if the provided idempotency key already exists in the database. It retrieves the fingerprint, status, response code, response body, and whether the key is abandoned. If the key is found and matches the provided fingerprint, it returns the existing response. If the key is still in progress or has been abandoned, it returns an appropriate error indicating that the request is still in progress or that the key has been refused. The function uses a database transaction to ensure atomicity and consistency when checking for existing keys.
func (s *Store) existing(ctx context.Context, tx pgx.Tx, k Key) (Response, error) {
	var (
		fingerprint, body []byte
		status            string
		code              *int
		abandoned         bool
	)
	err := tx.QueryRow(ctx, `
		SELECT fingerprint, status, response_code, response_body, locked_at < now() - $3::interval
		FROM idempotency_keys
		WHERE scope = $1 AND key = $2
		FOR UPDATE`,
		k.Scope, k.Value, lease).Scan(&fingerprint, &status, &code, &body, &abandoned)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Response{}, ErrInProgress
		}
		return Response{}, fmt.Errorf("get key: %w", err)
	}

	switch {
	case !bytes.Equal(fingerprint, k.Fingerprint):
		return Response{}, ErrKeyRefused
	case status == "completed":
		return Response{Status: *code, Body: body, Replayed: true}, nil
	case !abandoned:
		return Response{}, ErrInProgress
	}

	// If the key is abandoned, we can claim it by updating the locked_at timestamp to the current time. This allows us to reuse the key for a new request while ensuring that the previous request is no longer considered in progress.
	_, err = tx.Exec(ctx, `
		UPDATE idempotency_keys
		SET locked_at = now()
		WHERE scope = $1 AND key = $2`,
		k.Scope, k.Value)
	if err != nil {
		return Response{}, fmt.Errorf("claim abandoned key: %w", err)
	}

	return Response{}, nil
}

// attempt executes the provided work function within a database transaction. It attempts to complete the idempotent request by updating the status of the idempotency key to "completed" and storing the response code and body. If the work function returns an error, it propagates that error. If the key is still in progress or has been abandoned, it returns an appropriate error indicating that the request is still in progress.
func (s *Store) attempt(ctx context.Context, k Key, work func(tg pgx.Tx) (Response, error)) (Response, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return Response{}, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback(ctx)

	res, err := work(tx)
	if err != nil {
		return Response{}, err
	}

	tag, err := tx.Exec(ctx, `
		UPDATE idempotency_keys
		SET status = 'completed', response_code = $3, response_body = $4,completed_at=now()
		WHERE scope = $1 AND key = $2 AND status = 'in_progress'`,
		k.Scope, k.Value, res.Status, res.Body)
	if err != nil {
		return Response{}, fmt.Errorf("complete key: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return Response{}, ErrInProgress
	}

	if err := tx.Commit(ctx); err != nil {
		return Response{}, fmt.Errorf("commit: %w", err)
	}
	return res, nil
}

// release releases the provided idempotency key by deleting it from the database. It is called when a request fails or is abandoned, allowing the key to be reused for future requests. The function uses a context with a timeout to ensure that the release operation does not hang indefinitely, and it logs any errors encountered during the release process.
func (s *Store) release(ctx context.Context, k Key) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, err := s.pool.Exec(ctx, `
		DELETE FROM idempotency_keys
		WHERE scope = $1 AND key = $2 AND status = 'in_progress'`,
		k.Scope, k.Value)
	if err != nil {
		slog.WarnContext(ctx, "release idempotency key", "err", err)
	}
}

// Cleanup periodically deletes expired idempotency keys from the database. It runs in a separate goroutine and uses a ticker to trigger the cleanup operation at the specified interval. The function logs any errors encountered during the cleanup process and continues to run until the provided context is canceled.
func (s *Store) Cleanup(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		tag, err := s.pool.Exec(ctx, `
			DELETE FROM idempotency_keys
			WHERE expires_at < now()`)
		if err != nil {
			slog.WarnContext(ctx, "delete expired idempotency keys", "err", err)
			continue
		}
		slog.InfoContext(ctx, "deleted expired idempotency keys", "count", tag.RowsAffected())
	}
}
