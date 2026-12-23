package transfer

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"
)

// saga defines the steps of a transfer and what to do when a step fails. Each step is idempotent, so if it fails we can retry it until it succeeds or is rejected.
var saga = map[State]struct {
	name           string
	run            func(Wallet, context.Context, Transfer) error
	next, rejected State
}{
	Pending:      {"hold", Wallet.Hold, FundsHeld, Failed},
	FundsHeld:    {"capture", Wallet.Capture, Completed, Compensating},
	Compensating: {"release", Wallet.Release, Reversed, ""},
}

// Orchestrator is the SAGA orchestrator that runs the transfer steps in SAGA one step at a time. Any number of orchestrators can run: claims and versions keep them out of each other's way.
type Orchestrator struct {
	store     *Store
	wallet    Wallet
	logger    *slog.Logger
	wake      chan struct{}
	BatchSize int           // transfers per claim
	Lease     time.Duration // how long a claim lasts before it can be stolen by another orchestrator
	Poll      time.Duration
	Backoff   time.Duration // the first retry delay
}

func NewOrchestrator(store *Store, wallet Wallet, logger *slog.Logger) *Orchestrator {
	return &Orchestrator{
		store: store, wallet: wallet, logger: logger, wake: make(chan struct{}, 1),
		BatchSize: 10, Lease: 10 * time.Second, Poll: time.Second, Backoff: time.Second,
	}
}

// Wake signals the orchestrator to wake up and check for transfers to process.
func (o *Orchestrator) Wake() {
	select {
	case o.wake <- struct{}{}:
	default: // a wake is already queued, no need to queue another
	}
}

// Run claims due transfers and runs their next step, until the context is canceled.
func (o *Orchestrator) Run(ctx context.Context) {
	o.logger.Info("orchestrator started", "lease", o.Lease)
	for ctx.Err() == nil {
		n, err := o.RunOnce(ctx)
		if err != nil && ctx.Err() == nil {
			o.logger.Warn("claim transfers", "err", err)
		}
		if n > 0 {
			continue // next steps might be ready, so don't sleep
		}
		select {
		case <-ctx.Done():
		case <-o.wake:
		case <-time.After(o.Poll):
		}
	}
}

// RunOnce claims a batch of due transfers and runs their next step.
func (o *Orchestrator) RunOnce(ctx context.Context) (int, error) {
	batch, err := o.store.Claim(ctx, o.BatchSize, o.Lease)
	if err != nil {
		return 0, err
	}
	var wg sync.WaitGroup
	for _, t := range batch {
		wg.Go(func() {
			// A step that has started finishes, even during a shutdown.
			o.step(context.WithoutCancel(ctx), t)
		})
	}
	wg.Wait()
	return len(batch), nil
}

// step runs the next step of a transfer and records the result in the store. If the step fails, it is retried with exponential backoff until it succeeds or is rejected.
func (o *Orchestrator) step(ctx context.Context, t Transfer) {
	s := saga[t.State]
	log := o.logger.With("transfer", t.ID, "step", s.name)
	err := s.run(o.wallet, ctx, t)
	var rejection *Rejection
	switch {
	case err == nil:
		t, err := o.store.Advance(ctx, t, s.next, Step{s.name, "succeeded", ""})
		if err == nil {
			log.Info("step succeeded", "state", t.State)
		}
	case errors.As(err, &rejection) && s.rejected != "":
		t.FailureReason = rejection.Reason
		t, err := o.store.Advance(ctx, t, s.rejected, Step{s.name, "rejected", rejection.Reason})
		if err == nil {
			log.Warn("step rejected", "state", t.State, "reason", t.FailureReason)
		}
	default:
		// Maybe next time the step will succeed, so we retry it. A timeout doesn't mean the step failed, retry is the same idempotent call.
		delay := o.backoff(t.attempts)
		log.Warn("step failed, retrying", "attempt", t.attempts+1, "in", delay, "err", err)
		err = o.store.Retry(ctx, t, Step{s.name, "failed", err.Error()}, time.Now().Add(delay))
	}
	if errors.Is(err, ErrStale) {
		log.Info("transfer moved on without us")
	} else if err != nil {
		// the lease runs out: the transfer will be retried by another orchestrator
		log.Error("record step", "err", err)
	}
}

// backoff returns the exponential backoff delay for a given number of attempts, with a random jitter. The delay is capped at 1 minute.
func (o *Orchestrator) backoff(attempts int32) time.Duration {
	d := min(o.Backoff<<min(attempts, 16), time.Minute)
	return (d/2 + rand.N(d/2+1)).Round(time.Millisecond)
}
