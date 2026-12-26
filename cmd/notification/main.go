package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/NR3101/payments/internal/notification"
	"github.com/NR3101/payments/internal/platform/config"
	"github.com/NR3101/payments/internal/platform/httpx"
	"github.com/NR3101/payments/internal/platform/logging"
	"github.com/NR3101/payments/internal/platform/natsx"
	"github.com/NR3101/payments/internal/platform/postgres"
	"github.com/NR3101/payments/internal/transfer/transferevents"
	"github.com/NR3101/payments/internal/wallet/walletevents"
	"github.com/nats-io/nats.go/jetstream"
)

var version = "dev"

func main() {
	replay := flag.Bool("replay-dead-letters", false, "send the dead letters again and exit ")
	flag.Parse()
	cfg, err := loadConfig(config.New(os.LookupEnv))
	if err != nil {
		fmt.Fprintln(os.Stderr, "notification:", err)
		os.Exit(2)
	}

	logger := logging.New(os.Stdout, logging.Options{
		Service: "notification",
		Version: version,
		Level:   cfg.LogLevel,
		Format:  cfg.LogFormat,
	})

	// Set the default logger for the slog package to our custom logger so that all logs from the standard library and other packages are captured by our logger.
	slog.SetDefault(logger)
	logger.Info("starting notification service", "env", cfg.Env, "log_level", cfg.LogLevel.String())

	pool, err := postgres.NewPool(context.Background(), cfg.DatabaseURL, int32(cfg.DBMaxConns))
	if err != nil {
		logger.Error("failed to connect to postgres", "err", err)
		os.Exit(1)
	}
	logger.Info("connected to postgres", "max_conns", pool.Config().MaxConns)

	// Create a new Notifier instance with the necessary dependencies.
	notifier := notification.NewNotifier(
		notification.NewStore(pool),
		notification.AuthUsers{BaseURL: cfg.AuthURL, Client: &http.Client{Timeout: 5 * time.Second}},
		notification.SMTP{Addr: cfg.SMPTAddr, From: "no-reply@payments.example"},
		logger,
	)
	// If the replay flag is set, replay dead letters and exit.
	if *replay {
		n, err := notifier.Replay(context.Background())
		pool.Close()
		if err != nil {
			logger.Error("replay dead letters", "err", err)
			os.Exit(1)
		}
		logger.Info("replayed dead letters", "sent", n)
		return
	}

	// NATS and JetStream setup:
	nc, err := natsx.Connect(cfg.NATSURL, "notification", logger)
	if err != nil {
		logger.Error("failed to connect to NATS", "err", err)
		os.Exit(1)
	}
	logger.Info("connected to NATS", "url", nc.ConnectedUrl())
	js, err := jetstream.New(nc)
	if err != nil {
		logger.Error("failed to create JetStream", "err", err)
		os.Exit(1)
	}

	mux := http.NewServeMux()
	// Health and readiness endpoints
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteJSON(w, r, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := pool.Ping(ctx); err != nil {
			logger.WarnContext(ctx, "not ready: database unreachable", "err", err)
			httpx.WriteJSON(w, r, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
			return
		}
		httpx.WriteJSON(w, r, http.StatusOK, map[string]string{"status": "ready"})
	})
	// Catch-all handler for unmatched routes
	mux.HandleFunc("/", httpx.NotFound)

	srv := &http.Server{
		Addr: cfg.HTTPAddr,
		Handler: httpx.Chain(mux,
			httpx.RequestID,
			httpx.AccessLog(logger),
			httpx.Recover(logger),
		),
		ReadHeaderTimeout: 5 * time.Second,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// One durable consumer per stream/subject. We dont create the stream themselves here, the services that publish to them do that.
	var consumers []jetstream.ConsumeContext
	for stream, subject := range map[string]string{
		transferevents.Stream: "transfer.events.>",
		walletevents.Stream:   walletevents.Subject(walletevents.TransferCompleted),
	} {
		cc, err := notifier.Consume(ctx, js, stream, subject)
		if err != nil {
			logger.Error("consume", "err", err)
			os.Exit(1)
		}
		consumers = append(consumers, cc)
	}

	go func() {
		logger.Info("notification service listening", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("server error", "error", err)
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	logger.Info("shutting down notification service gracefully")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("http shutdown failed", "err", err)
	}
	logger.Info("http server stopped")

	// Stop pulling and finish the messages we already have. One that's cut short is delivered again: at least once delivery.
	for _, cc := range consumers {
		cc.Drain()
		<-cc.Closed()
	}
	logger.Info("consumers stopped")

	nc.Close()
	pool.Close()
	logger.Info("nats and db pool closed")
}
