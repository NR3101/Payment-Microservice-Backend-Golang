package outbox

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go/jetstream"
)

// Relay publishes events from the outbox table to JetStream, oldest first and marks them published. That's 2 writes again and a crash in b/w publishes events twice: delivery is at-least-once. JetStream drops the second copy bcz both carry the same event ID as Nats-Msg-Id.
type Relay struct {
	pool      *pgxpool.Pool
	js        jetstream.JetStream
	logger    *slog.Logger
	BatchSize int
	MaxWait   time.Duration
}

func NewRelay(pool *pgxpool.Pool, js jetstream.JetStream, logger *slog.Logger) *Relay {
	return &Relay{pool: pool, js: js, logger: logger, BatchSize: 100, MaxWait: 5 * time.Second}
}

// message is one outbox row to be published to JetStream.
type message struct {
	Seq     int64
	EventID uuid.UUID
	Subject string
	Payload []byte
}

// PublishBatch reads a batch of unpublished events from the outbox table, publishes them to JetStream and marks them published. It returns the number of events published and an error if any.
func (r *Relay) PublishBatch(ctx context.Context) (int, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("outbox: begin: %w", err)
	}
	defer tx.Rollback(ctx)

	// FOR UPDATE locks the rows until we commit, so that other relay instances skip them. SKIP LOCKED is important for horizontal scaling: if 2 relays run at the same time, they don't block each other and each one gets a different batch.
	rows, _ := tx.Query(ctx, `
				SELECT seq, event_id, subject, payload FROM outbox
				WHERE published_at IS NULL
				ORDER BY seq
				LIMIT $1
				FOR UPDATE SKIP LOCKED`, r.BatchSize)
	batch, err := pgx.CollectRows(rows, pgx.RowToStructByPos[message])
	if err != nil {
		return 0, fmt.Errorf("outbox: read: %w", err)
	}

	var published []int64
	var pubErr error
	for _, m := range batch {
		_, pubErr = r.js.Publish(ctx, m.Subject, m.Payload, jetstream.WithMsgID(m.EventID.String()))
		if pubErr != nil {
			// Stop here so no event overtakes another one and we don't mark it published. The next relay run will retry this event and the ones after it.
			pubErr = fmt.Errorf("outbox: publish %s: %w", m.EventID, pubErr)
			break
		}
		published = append(published, m.Seq)
	}
	if len(published) == 0 {
		return 0, pubErr
	}

	// Mark the published events as published, even when a later one failed to publish. The next relay run will retry the failed one and the ones after it, but not the ones that were already published.
	_, err = tx.Exec(ctx, `
		UPDATE outbox
		SET published_at = NOW()
		WHERE seq = ANY($1)`, published)
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		return 0, fmt.Errorf("outbox: mark published: %w", err)
	}

	return len(published), pubErr
}

// Run publishes events until the context is canceled. After a full batch it goes again right away, but if it reads less than a full batch it waits until Postgres says there are more events or until a specified time which doubles each time there's nothing to do.
func (r *Relay) Run(ctx context.Context) {
	r.logger.Info("outbox relay started", "batch_size", r.BatchSize)
	wake := make(chan struct{}, 1)
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() {
		r.listen(ctx, wake)
	})

	const minWait = 50 * time.Millisecond
	wait := minWait
	for {
		n, err := r.PublishBatch(ctx)
		if err != nil && ctx.Err() == nil {
			r.logger.Warn("outbox relay: publish failed, will retry", "err", err)
		}
		// If we published a full batch
		if n == r.BatchSize {
			wait = minWait
			continue // There might be more events to publish, so go again right away.
		}
		// Else wait for either a notification from Postgres that there are more events to publish or a timeout that doubles each time there's nothing to do.
		select {
		case <-ctx.Done():
			return
		case <-wake:
			wait = minWait
		case <-time.After(wait):
			wait = min(wait*2, r.MaxWait)
		}
	}
}

// listen waits for Postgres NOTIFY messages that a trigger on the outbox table sent each time a transaction that wrote events commits. If the connection fails, Run still polls and listen connects again on the next iteration.
func (r *Relay) listen(ctx context.Context, wake chan<- struct{}) {
	for ctx.Err() == nil {
		err := r.waitForNotifications(ctx, wake)
		if ctx.Err() != nil {
			return
		}
		r.logger.Warn("outbox relay: listen failed, polling only", "err", err)
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
	}
}

// waitForNotifications waits for Postgres NOTIFY messages that a trigger on the outbox table sent each time a transaction that wrote events commits. It returns an error if the connection fails.
func (r *Relay) waitForNotifications(ctx context.Context, wake chan<- struct{}) error {
	pc, err := r.pool.Acquire(ctx)
	if err != nil {
		return err
	}

	// A listening connection cant go back to the pool, so we hijack it and close it when we're done. The pool will create a new one next time.
	conn := pc.Hijack()
	defer conn.Close(context.Background())

	if _, err := conn.Exec(ctx, "LISTEN outbox"); err != nil {
		return err
	}
	for {
		if _, err := conn.WaitForNotification(ctx); err != nil {
			return err
		}
		select {
		case wake <- struct{}{}:
		default: // a wake-up is already queued, no need to queue another one.
		}
	}
}
