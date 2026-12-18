package natsx

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// Connect connects to a NATS server with the given URL and client name, which shows up in the server's list of connections so we can tell which client is which. Once connected the client will automatically reconnect if the connection is lost. The logger is used to log connection events and errors.
func Connect(url, name string, logger *slog.Logger) (*nats.Conn, error) {
	nc, err := nats.Connect(url,
		nats.Name(name),
		nats.Timeout(2*time.Second),
		nats.MaxReconnects(-1), // Keep trying to reconnect forever.
		nats.ReconnectWait(time.Second),
		// While disconnected publishing fails right away, instead of waiting in a buffer.
		nats.ReconnectBufSize(-1),
		nats.DisconnectErrHandler(func(_ *nats.Conn, err error) {
			if err != nil {
				logger.Warn("nats disconnected", "err", err)
			}
		}),
		nats.ReconnectHandler(func(nc *nats.Conn) {
			logger.Warn("nats reconnected", " url", nc.ConnectedUrl())
		}),
		nats.ErrorHandler(func(_ *nats.Conn, sub *nats.Subscription, err error) {
			if sub != nil {
				logger.Error("nats subscription error", "subject", sub.Subject, "err", err)
			}
			logger.Error("nats error", "err", err)
		}),
	)
	if err != nil {
		return nil, fmt.Errorf("nats: connect to %s: %w", url, err)
	}
	return nc, nil
}

// EnsureStream creates a stream or updates it if it already exists with the provided configuration. Every instance of the service can call it at startup any number of times, and a changed config rolls out with next deployment.
func EnsureStream(ctx context.Context, js jetstream.JetStream, cfg jetstream.StreamConfig) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	stream, err := js.CreateOrUpdateStream(ctx, cfg)
	if err != nil {
		return fmt.Errorf("nats: stream %s: %w", cfg.Name, err)
	}
	slog.InfoContext(ctx, "stream ready", "stream", cfg.Name, "subjects", cfg.Subjects, "messages", stream.CachedInfo().State.Msgs)
	return nil
}
