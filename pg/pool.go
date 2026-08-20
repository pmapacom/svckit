package pg

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// NewPool opens a configured pgxpool and verifies connectivity. Every service
// uses it instead of pgxpool.New so pool sizing is consistent and tunable.
//
// pgxpool.ParseConfig already applies pgx's sane defaults — connection lifetime
// (1h), idle time (30m), health-check period (1m) — and honours any pool_* the
// URL overrides. The gap this closes is the connection-count floor: pgx defaults
// MaxConns to max(4, NumCPU) and MinConns to 0, which is thin for a service
// serving unary RPCs alongside a streaming listener (e.g. message.Subscribe). We
// only RAISE floors, so a deploy can still set a larger pool via the URL
// (pool_max_conns, pool_min_conns, …) and lockstep reconnects are staggered.
func NewPool(ctx context.Context, url string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	if cfg.MaxConns < 10 {
		cfg.MaxConns = 10
	}
	if cfg.MinConns < 2 {
		cfg.MinConns = 2
	}
	if cfg.MaxConnLifetimeJitter == 0 {
		// Stagger recycling so a whole pool doesn't reconnect in lockstep.
		cfg.MaxConnLifetimeJitter = 5 * time.Minute
	}

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return pool, nil
}
