package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func NewPool(ctx context.Context, dsn string, maxConns int32) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("failed to parse database config: %w", err)
	}

	cfg.MinConns = min(2, maxConns)                 // Min. number of connections in the pool
	cfg.MaxConns = maxConns                         // Max. number of connections in the pool
	cfg.MaxConnLifetime = time.Hour                 // Max. lifetime of a connection in the pool
	cfg.MaxConnLifetimeJitter = 5 * time.Minute     // Jitter to add randomness to the max connection lifetime(so that not all connections are closed at the same time)
	cfg.MaxConnIdleTime = 15 * time.Minute          // Max. idle time of a connection in the pool
	cfg.HealthCheckPeriod = 30 * time.Second        // Period between health checks of idle connections in the pool
	cfg.ConnConfig.ConnectTimeout = 5 * time.Second // Timeout for establishing a new connection to the database

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to create database pool: %w", err)
	}

	// Ping the database to ensure the connection is valid since creating a pool does not actually establish a db connection(Connections are established lazily when needed)
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("failed to ping database: %w", err)
	}

	return pool, nil
}
