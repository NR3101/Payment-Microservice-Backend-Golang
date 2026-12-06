package redis

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

// NewClient creates a new Redis client with the provided URL and default options. It sets timeouts for dialing, reading, and writing, as well as retry settings. The function also configures a custom logger for the Redis client to log debug information using the slog package.
func NewClient(url string) (*goredis.Client, error) {
	opts, err := goredis.ParseURL(url)
	if err != nil {
		return nil, fmt.Errorf("parse redis url: %w", err)
	}

	opts.DialTimeout = 500 * time.Millisecond
	opts.ReadTimeout = 200 * time.Millisecond
	opts.WriteTimeout = 200 * time.Millisecond
	opts.DialerRetries = 1
	opts.MaxRetries = -1
	goredis.SetLogger(logger{})

	return goredis.NewClient(opts), nil
}

type logger struct{}

// Printf logs a formatted message at the debug level using the slog package. It is used by the Redis client to log debug information, such as connection attempts and command execution details.
func (logger) Printf(ctx context.Context, format string, v ...any) {
	slog.DebugContext(ctx, fmt.Sprintf(format, v...), "component", "go-redis")
}
