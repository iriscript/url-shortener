// Package database owns the PostgreSQL connection of the service and applies the
// schema migrations.
//
// The database is optional: with no DSN configured [New] reports
// [ErrNotConfigured] and the service falls back to the file or the in-memory
// store, while GET /ping answers 500. Every method of [DB] tolerates a nil
// receiver, so the handlers can be wired to a database that was never opened.
package database

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iriscript/url-shortener/internal/config"
)

// ErrNotConfigured means no connection string was configured, so there is no
// database to talk to.
var ErrNotConfigured = errors.New("database is not configured")

// DB is the connection pool of the service. Build one with [New] and release it
// with [DB.Close].
type DB struct {
	pool *pgxpool.Pool
}

// New opens a connection pool for cfg.DSN. It reports [ErrNotConfigured] when
// the DSN is empty, which callers are expected to treat as "run without a
// database" rather than as a failure. Opening the pool is lazy, so a wrong DSN
// usually surfaces on the first [DB.Ping] rather than here.
func New(ctx context.Context, cfg config.DatabaseConfig) (*DB, error) {
	if cfg.DSN == "" {
		return nil, ErrNotConfigured
	}

	pool, err := pgxpool.New(ctx, cfg.DSN)
	if err != nil {
		return nil, fmt.Errorf("failed to create connection pool: %w", err)
	}

	return &DB{pool: pool}, nil
}

// Pool returns the underlying pgx pool, which is what
// repository.NewPostgresRepository runs its queries on. It returns nil for a nil
// DB.
func (db *DB) Pool() *pgxpool.Pool {
	if db == nil {
		return nil
	}

	return db.pool
}

// Ping checks that the database answers. It reports [ErrNotConfigured] when
// there is no pool to ping, which is what makes GET /ping answer 500 on a
// service started without a database.
func (db *DB) Ping(ctx context.Context) error {
	if db == nil || db.pool == nil {
		return ErrNotConfigured
	}

	if err := db.pool.Ping(ctx); err != nil {
		return fmt.Errorf("failed to ping the database: %w", err)
	}

	return nil
}

// Close releases the pool. It is safe to call on a nil DB and more than once.
func (db *DB) Close() error {
	if db == nil || db.pool == nil {
		return nil
	}

	db.pool.Close()
	db.pool = nil

	return nil
}
