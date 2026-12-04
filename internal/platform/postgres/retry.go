package postgres

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// MaxAttempts defines the maximum number of retry attempts for a database operation.
const MaxAttempts = 5

// Retry executes the provided function with retry logic for transient database errors. It retries the function up to MaxAttempts times with exponential backoff if the error is considered retryable (e.g., serialization failures or deadlocks). If the context is canceled, it returns the last encountered error.
func Retry(ctx context.Context, fn func() error) error {
	backoff := 10 * time.Millisecond
	for attempt := 1; ; attempt++ {
		err := fn()
		if err == nil || !retryable(err) {
			return err
		}
		if attempt == MaxAttempts {
			return fmt.Errorf("gave up after %d attempts: %w", attempt, err)
		}

		// Wait for a random duration between 0 and backoff before retrying. This helps to avoid thundering herd problems where multiple clients retry at the same time.
		select {
		case <-time.After(rand.N(backoff)):
		case <-ctx.Done():
			return err
		}
		backoff *= 2
	}
}

// retryable determines whether the provided error is considered retryable. It checks if the error is a PostgreSQL error and if its code corresponds to known retryable errors, such as serialization failures or deadlocks. If the error is retryable, it returns true; otherwise, it returns false.
func retryable(err error) bool {
	pgErr, ok := errors.AsType[*pgconn.PgError](err)
	if !ok {
		return false
	}

	switch pgErr.Code {
	case "40001", "40P01": // serialization_failure, deadlock_detected
		return true
	}
	return false
}
