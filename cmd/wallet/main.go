package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	walletv1 "github.com/NR3101/payments/gen/go/wallet/v1"
	"github.com/NR3101/payments/internal/platform/authn"
	"github.com/NR3101/payments/internal/platform/config"
	"github.com/NR3101/payments/internal/platform/grpcx"
	"github.com/NR3101/payments/internal/platform/httpx"
	"github.com/NR3101/payments/internal/platform/idempotency"
	"github.com/NR3101/payments/internal/platform/logging"
	"github.com/NR3101/payments/internal/platform/natsx"
	"github.com/NR3101/payments/internal/platform/outbox"
	"github.com/NR3101/payments/internal/platform/postgres"
	"github.com/NR3101/payments/internal/platform/redis"
	"github.com/NR3101/payments/internal/wallet"
	"github.com/NR3101/payments/internal/wallet/walletevents"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"
)

var version = "dev"

func main() {
	cfg, err := loadConfig(config.New(os.LookupEnv))
	if err != nil {
		fmt.Fprintln(os.Stderr, "wallet:", err)
		os.Exit(2)
	}

	logger := logging.New(os.Stdout, logging.Options{
		Service: "wallet",
		Version: version,
		Level:   cfg.LogLevel,
		Format:  cfg.LogFormat,
	})

	// Set the default logger for the slog package to our custom logger so that all logs from the standard library and other packages are captured by our logger.
	slog.SetDefault(logger)
	logger.Info("starting wallet service", "env", cfg.Env, "log_level", cfg.LogLevel.String())

	pool, err := postgres.NewPool(context.Background(), cfg.DatabaseURL, int32(cfg.DBMaxConns))
	if err != nil {
		logger.Error("failed to connect to postgres", "err", err)
		os.Exit(1)
	}
	logger.Info("connected to postgres", "max_conns", pool.Config().MaxConns)

	// Create a new Redis client using the provided Redis URL. If the connection fails, log an error and exit the application.If Redis is unreachable, log a warning and indicate that idempotency keys will use the database instead.
	rdb, err := redis.NewClient(cfg.RedisURL)
	if err != nil {
		logger.Error("failed to connect to redis", "err", err)
		os.Exit(1)
	}
	if err := rdb.Ping(context.Background()).Err(); err != nil {
		logger.Warn("redis unreachable, idempotency keys uses database", "err", err)
	} else {
		logger.Info("connected to redis")
	}

	// NATS and JetStream setup:
	nc, err := natsx.Connect(cfg.NATSURL, "wallet", logger)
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
	if err := natsx.EnsureStream(context.Background(), js, walletevents.StreamConfig(cfg.NATSReplicas)); err != nil {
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

	// Wallet service API setup, every route needs an access token except for the health and readiness endpoints, which are public.
	svc := wallet.NewService(wallet.NewStore(pool))
	keys := idempotency.NewStore(pool, rdb)
	api := http.NewServeMux()
	wallet.NewHandler(svc, keys).Register(api)
	api.HandleFunc("/", httpx.NotFound)
	mux.Handle("/v1/", verifier.Require(api))

	// Catch-all handler for unmatched routes
	mux.HandleFunc("/", httpx.NotFound)

	// gRPC server setup: Every RPC needs an access token except for the health check service and holds: sagas call those for users who may be long gone and don't have a valid token anymore.Gateway never routes to them.
	noToken := []string{
		healthpb.Health_ServiceDesc.ServiceName,
		walletv1.HoldService_ServiceDesc.ServiceName,
	}
	grpcSrv := grpcx.NewServer(logger, verifier.UnaryInterceptor(noToken...))
	walletv1.RegisterWalletServiceServer(grpcSrv, wallet.NewGRPCServer(svc, keys))
	walletv1.RegisterHoldServiceServer(grpcSrv, wallet.NewHoldServer(svc))
	healthSrv := health.NewServer()
	healthpb.RegisterHealthServer(grpcSrv, healthSrv)

	// Register reflection service on gRPC server for development and debugging purposes. This allows clients(like grpccurl) to query the server for available services and methods.
	if cfg.Env == "development" {
		reflection.Register(grpcSrv)
	}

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

	// Start the idempotency key cleanup in a separate goroutine. This routine will periodically delete expired idempotency keys from the database to prevent the accumulation of stale keys.
	go keys.Cleanup(ctx, time.Hour)

	// Outbox relay publishes our events to NATS. It has a context of it own so it keeps publishing while the servers drain and stops after them.
	relayCtx, stopRelay := context.WithCancel(context.Background())
	var relay sync.WaitGroup
	relay.Go(func() {
		outbox.NewRelay(pool, js, logger).Run(relayCtx)
	})

	go func() {
		logger.Info("wallet service listening", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("server error", "error", err)
			os.Exit(1)
		}
	}()

	// Start the gRPC server in a separate goroutine. It listens on the specified gRPC address and serves incoming gRPC requests. If the server fails to start or encounters an error, it logs the error and exits the application.
	lis, err := net.Listen("tcp", cfg.GRPCAddr)
	if err != nil {
		logger.Error("gRPC listen", "err", err)
		os.Exit(1)
	}
	go func() {
		logger.Info("gRPC server listening", "addr", cfg.GRPCAddr)
		if err := grpcSrv.Serve(lis); err != nil {
			logger.Error("gRPC server failed", "err", err)
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	logger.Info("shutting down wallet service gracefully")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()

	// Shutdown the gRPC health server to stop responding to health check requests. This is done before shutting down the main gRPC server to ensure that any ongoing health checks are completed and that the service is marked as unhealthy before it stops accepting new requests.
	healthSrv.Shutdown()
	// After that we initiate the shutdown of both the HTTP and gRPC servers concurrently using a WaitGroup to wait for both shutdowns to complete. This ensures that all ongoing requests are completed before the application exits, allowing for a graceful shutdown of the service.
	var wg sync.WaitGroup
	wg.Go(func() {
		if err := srv.Shutdown(shutdownCtx); err != nil {
			logger.Error("http shutdown failed", "err", err)
		}
	})
	wg.Go(func() { grpcx.Shutdown(shutdownCtx, grpcSrv) })
	wg.Wait()
	logger.Info("all servers stopped gracefully")

	// Stop the outbox relay after the servers have stopped. A batch that was in the middle of being published rolls back and goes out on next start: at-least-once delivery is guaranteed.
	stopRelay()
	relay.Wait()
	logger.Info("outbox relay stopped gracefully")

	// Close all the connections at last so requests that are still being processed can finish before the connections are closed.
	nc.Close()
	pool.Close()
	rdb.Close()
	logger.Info("NATS, database pool and redis client closed")
}
