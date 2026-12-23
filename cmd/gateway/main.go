package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/NR3101/payments/internal/gateway"
	"github.com/NR3101/payments/internal/platform/authn"
	"github.com/NR3101/payments/internal/platform/config"
	"github.com/NR3101/payments/internal/platform/logging"
	"github.com/NR3101/payments/internal/platform/redis"
	"github.com/NR3101/payments/internal/wallet/walletclient"
)

var version = "dev" // version is set at build time using -ldflags "-X main.version=1.2.3"

func main() {
	cfg, err := loadConfig(config.New(os.LookupEnv))
	if err != nil {
		// There is no logger yet as its configuration is part of the config, so we print to stderr and exit with a non-zero status code.
		fmt.Fprintln(os.Stderr, "gateway:", err)
		os.Exit(2)
	}
	logger := logging.New(os.Stdout, logging.Options{
		Service: "gateway",
		Version: version,
		Level:   cfg.LogLevel,
		Format:  cfg.LogFormat,
	})
	slog.SetDefault(logger) // Set the default logger for the slog package to our configured logger.
	logger.Info("starting", "env", cfg.Env, "log_level", cfg.LogLevel.String())

	pub, err := authn.ReadPublicKey(cfg.PublicKeyFile)
	if err != nil {
		logger.Error("read auth public key", "err", err)
		os.Exit(1)
	}
	// Redis only holds limits and is not used for caching, so we can use a short timeout for Redis operations.
	rdb, err := redis.NewClient(cfg.RedisURL)
	if err != nil {
		logger.Error("connect to redis", "err", err)
		os.Exit(1)
	}
	// one client for the whole service, every request shares its connection
	wallet, err := walletclient.New(cfg.WalletAddr, 5*time.Second)
	if err != nil {
		logger.Error("wallet client", "err", err)
		os.Exit(1)
	}

	// Create an HTTP server with the configured address, handler, timeouts, and logging. The handler is created by the gateway.New function, which takes a Config struct with the necessary dependencies and settings.
	srv := &http.Server{
		Addr: cfg.HTTPAddr,
		Handler: gateway.New(gateway.Config{
			AuthURL:   cfg.AuthURL,
			Transfers: cfg.TransferURL,
			Wallet:    wallet,
			Verifier:  authn.NewVerifier(pub),
			Redis:     rdb,
			IPLimit:   cfg.IPLimit,
			UserLimit: cfg.UserLimit,
			Origins:   cfg.Origins,
			Logger:    logger,
		}),
		ReadHeaderTimeout: 5 * time.Second,  // slowloris protection: headers sent a byte at a time, so we limit the time to read them all
		ReadTimeout:       10 * time.Second, // whole request must be read within this time, including body
		WriteTimeout:      15 * time.Second, // whole response must be written within this time, including body
		IdleTimeout:       60 * time.Second, // keep-alive connections must be used within this time, or they are closed
		MaxHeaderBytes:    16 << 10,         // limit the size of request headers to 16KB, which is enough for most requests and prevents abuse
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		logger.Info("gateway listening", "addr", srv.Addr,
			"auth", cfg.AuthURL.String(), "wallet", cfg.WalletAddr, "transfer", cfg.TransferURL.String())
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("server failed", "err", err)
			os.Exit(1)
		}
	}()

	<-ctx.Done() // Wait for an interrupt signal to gracefully shut down the server.
	logger.Info("shutting down gateway gracefully")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("shutdown failed", "err", err)
	}
	logger.Info("server stopped")

	wallet.Close()
	rdb.Close()
	logger.Info("wallet and redis clients closed")
}
