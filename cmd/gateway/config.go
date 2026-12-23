package main

import (
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/NR3101/payments/internal/platform/config"
	"github.com/NR3101/payments/internal/platform/logging"
)

// Config holds the configuration for the gateway service.
type Config struct {
	Env             string
	HTTPAddr        string
	ShutdownTimeout time.Duration
	LogLevel        slog.Level
	LogFormat       string
	WalletAddr      string
	RedisURL        string
	PublicKeyFile   string
	IPLimit         int
	UserLimit       int
	Origins         []string
	AuthURL         *url.URL
	TransferURL     *url.URL
}

// loadConfig loads the configuration from environment variables using the config.Env helper. It returns a Config struct and any errors encountered during parsing.
func loadConfig(env *config.Env) (Config, error) {
	c := Config{
		Env:             env.OneOf("env", "development", "development", "production"),
		HTTPAddr:        env.String("GATEWAY_HTTP_ADDR", ":8080"),
		ShutdownTimeout: env.Duration("GATEWAY_SHUTDOWN_TIMEOUT", 10*time.Second),
		LogLevel:        config.Parse(env, "LOG_LEVEL", slog.LevelInfo, logging.ParseLevel),
		WalletAddr:      env.String("GATEWAY_WALLET_ADDR", "dns:///localhost:9081"),
		RedisURL:        env.String("GATEWAY_REDIS_URL", "redis://localhost:6379/0"),
		PublicKeyFile:   env.Required("GATEWAY_AUTH_PUBLIC_KEY_FILE"),
		IPLimit:         env.Int("GATEWAY_IP_LIMIT", 20),
		UserLimit:       env.Int("GATEWAY_USER_LIMIT", 120),
		Origins:         strings.Split(env.String("GATEWAY_CORS_ORIGINS", "http://localhost:5173"), ","),
		AuthURL:         config.Parse(env, "GATEWAY_AUTH_URL", &url.URL{Scheme: "http", Host: "localhost:8082"}, url.Parse),
		TransferURL:     config.Parse(env, "GATEWAY_TRANSFER_URL", &url.URL{Scheme: "http", Host: "localhost:8083"}, url.Parse),
	}

	format := "text"
	if c.Env == "production" {
		format = "json"
	}
	c.LogFormat = env.OneOf("LOG_FORMAT", format, "text", "json")

	if c.IPLimit < 1 || c.UserLimit < 1 {
		env.Invalid("GATEWAY_IP_LIMIT, GATEWAY_USER_LIMIT", "must be at least 1 a minute")
	}

	return c, env.Err()
}
