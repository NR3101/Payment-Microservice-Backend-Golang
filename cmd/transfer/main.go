package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/NR3101/payments/internal/platform/authn"
	"github.com/NR3101/payments/internal/platform/config"
	"github.com/NR3101/payments/internal/platform/httpx"
	"github.com/NR3101/payments/internal/platform/logging"
	"github.com/NR3101/payments/internal/platform/natsx"
	"github.com/NR3101/payments/internal/platform/outbox"
	"github.com/NR3101/payments/internal/platform/postgres"
	"github.com/NR3101/payments/internal/transfer"
	"github.com/NR3101/payments/internal/transfer/transferevents"
	"github.com/NR3101/payments/internal/wallet/walletclient"
	"github.com/nats-io/nats.go/jetstream"
)

var version = "dev"

func main() {
	cfg, err := loadConfig(config.New(os.LookupEnv))
	if err != nil {
		fmt.Fprintln(os.Stderr, "transfer:", err)
		os.Exit(2)
	}

	logger := logging.New(os.Stdout, logging.Options{
		Service: "transfer",
		Version: version,
		Level:   cfg.LogLevel,
		Format:  cfg.LogFormat,
	})

	// Set the default logger for the slog package to our custom logger so that all logs from the standard library and other packages are captured by our logger.
	slog.SetDefault(logger)
	logger.Info("starting transfer service", "env", cfg.Env, "log_level", cfg.LogLevel.String())

	pool, err := postgres.NewPool(context.Background(), cfg.DatabaseURL, int32(cfg.DBMaxConns))
	if err != nil {
		logger.Error("failed to connect to postgres", "err", err)
		os.Exit(1)
	}
	logger.Info("connected to postgres", "max_conns", pool.Config().MaxConns)

	// NATS and JetStream setup:
	nc, err := natsx.Connect(cfg.NATSURL, "transfer", logger)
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
	stream := transferevents.StreamConfig(cfg.NATSReplicas)
	if err := natsx.EnsureStream(context.Background(), js, stream); err != nil {
		logger.Error("failed to create stream", "err", err)
		os.Exit(1)
	}

	// Read the public key from the specified file for verifying JWT tokens.
	pub, err := authn.ReadPublicKey(cfg.PublicKeyFile)
	if err != nil {
		logger.Error("read auth public key", "err", err)
		os.Exit(1)
	}
	verifier := authn.NewVerifier(pub) // Create a new JWT verifier using the public key.

	// The wallet's grpc API. Each call gets 3 secs retries included
	wallet, err := walletclient.New(cfg.WalletAddr, 3*time.Second)
	if err != nil {
		logger.Error("wallet client", "err", err)
		os.Exit(1)
	}
	store := transfer.NewStore(pool)
	orchestrator := transfer.NewOrchestrator(store, transfer.NewWallet(wallet), logger)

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

	// Transfer API endpoints: The transfer API is asynchronous.A new transfer wakes the orchestrator up.
	api := http.NewServeMux()
	transfer.NewHandler(store, orchestrator.Wake).Register(api)
	api.HandleFunc("/", httpx.NotFound)
	mux.Handle("/v1/", verifier.Require(api))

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

	// The orchestrator and outbox relay run in separate goroutines and have a context of their own: they keep working as the server drains and stop after it in that order.
	orchCtx, stopOrch := context.WithCancel(context.Background())
	relayCtx, stopRelay := context.WithCancel(context.Background())
	var orch, relay sync.WaitGroup
	orch.Go(func() { orchestrator.Run(orchCtx) })
	relay.Go(func() { outbox.NewRelay(pool, js, logger).Run(relayCtx) })

	go func() {
		logger.Info("transfer service listening", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("server error", "error", err)
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	logger.Info("shutting down transfer service gracefully")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("http shutdown failed", "err", err)
	}
	logger.Info("http server stopped")

	stopOrch()
	orch.Wait()
	stopRelay()
	relay.Wait()
	logger.Info("orchestrator and outbox relay stopped")

	wallet.Close()
	nc.Close()
	pool.Close()
	logger.Info("wallet client, nats and database pool closed")
}
