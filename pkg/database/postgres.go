package database

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/pkg/logger"
	"go.uber.org/zap"
)

type DB struct {
	Pool *pgxpool.Pool
}

// PoolConfig sizes a service's connection pool. Every service shares one Postgres server's
// max_connections, so MaxConns multiplied by the number of services has to stay below it. Zero
// values keep pgx's defaults.
type PoolConfig struct {
	MaxConns        int32
	MinConns        int32
	MaxConnLifetime time.Duration
	MaxConnIdleTime time.Duration
}

func ConnectPostgres(ctx context.Context, connString string, poolConfig PoolConfig) (*DB, error) {
	cfg, err := pgxpool.ParseConfig(connString)
	if err != nil {
		return nil, fmt.Errorf("invalid postgres conn string: %w", err)
	}

	if poolConfig.MaxConns > 0 {
		cfg.MaxConns = poolConfig.MaxConns
	}
	if poolConfig.MinConns > 0 {
		cfg.MinConns = poolConfig.MinConns
	}
	if poolConfig.MaxConnLifetime > 0 {
		cfg.MaxConnLifetime = poolConfig.MaxConnLifetime
	}
	if poolConfig.MaxConnIdleTime > 0 {
		cfg.MaxConnIdleTime = poolConfig.MaxConnIdleTime
	}
	if cfg.MinConns > cfg.MaxConns {
		return nil, fmt.Errorf("invalid postgres pool: min connections %d exceeds max connections %d", cfg.MinConns, cfg.MaxConns)
	}

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to create pgxpool: %w", err)
	}

	pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	if err := pool.Ping(pingCtx); err != nil {
		// The pool reconnects on its own. Whether a service can run without it is up to the caller:
		// migrations, which run next, fail if the database is really unreachable.
		logger.Warn("Postgres ping failed, the pool will retry on query", zap.Error(err))
	}

	return &DB{Pool: pool}, nil
}

func (db *DB) Close() {
	if db.Pool != nil {
		db.Pool.Close()
	}
}
