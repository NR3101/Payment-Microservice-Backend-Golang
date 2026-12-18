// Command eventlog prints the wallet event as they happen. It's a durable consumer: stop it and it picks up where it left off. It can be used for debugging and auditing.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/NR3101/payments/internal/platform/events"
	"github.com/NR3101/payments/internal/platform/natsx"
	"github.com/NR3101/payments/internal/wallet/walletevents"
	"github.com/nats-io/nats.go/jetstream"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(logger); err != nil {
		logger.Error("eventlog failed", "err", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	nc, err := natsx.Connect(cmp.Or(os.Getenv("NATS_URL"), "nats://localhost:4222"), "eventlog", logger)
	if err != nil {
		return err
	}
	defer nc.Close()
	js, err := jetstream.New(nc)
	if err != nil {
		return err
	}

	consumer, err := js.CreateOrUpdateConsumer(ctx, walletevents.Stream, jetstream.ConsumerConfig{
		Durable:       "eventlog",
		Description:   "logs wallet events to stdout for development",
		FilterSubject: "wallet.events.>",
		DeliverPolicy: jetstream.DeliverAllPolicy,  // new consumer starts from the beginning of the stream, existing consumer continues from last acked message
		AckPolicy:     jetstream.AckExplicitPolicy, // requires explicit ack to mark message as processed, otherwise it will be redelivered
		AckWait:       30 * time.Second,            // wait for 30 seconds before redelivering unacked messages
		MaxDeliver:    5,
	})
	if err != nil {
		return fmt.Errorf("create consumer: %w", err)
	}

	cc, err := consumer.Consume(func(msg jetstream.Msg) {
		var evt events.Event
		if err := json.Unmarshal(msg.Data(), &evt); err != nil {
			// If we can't unmarshal the event, we can't process it. Log the error and terminate the message to prevent redelivery.
			logger.Error("bad event, skipping it", "subject", msg.Subject(), "err", err)
			msg.Term()
			return
		}
		meta, err := msg.Metadata()
		if err != nil {
			return
		}
		fmt.Printf("#%d %s %s about %s (delivery %d)\n", meta.Sequence.Stream, evt.OccurredAt.Format(time.TimeOnly), evt.Type, evt.AggregateID, meta.NumDelivered)
		msg.Ack()
	})
	if err != nil {
		return fmt.Errorf("consume: %w", err)
	}

	logger.Info("waiting for wallet events, press Ctrl+C to exit", "consumer", "eventlog")
	<-ctx.Done()
	cc.Stop()
	return nil
}
