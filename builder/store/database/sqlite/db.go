// Package sqlite manages SQLite connections for local stores.
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/Autumn-27/artex/config"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/sqlitedialect"
	_ "modernc.org/sqlite"
)

// Operator binds store queries to a pool or the caller's transaction.
type Operator struct {
	Core bun.IDB
}

type DB struct {
	Operator
	BunDB *bun.DB

	// Initialized before publication. Compaction runs under the recorder writer lock.
	incrementalVacuum bool

	closeOnce sync.Once
	closeErr  error
}

// NewDB opens an independent database owned by the caller.
func NewDB(ctx context.Context, cfg config.SQLite) (*DB, error) {
	if strings.TrimSpace(cfg.Path) == "" || strings.ContainsRune(cfg.Path, 0) {
		return nil, errors.New("invalid SQLite path")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	dsn := cfg.Path
	if cfg.Path != ":memory:" {
		path, err := filepath.Abs(cfg.Path)
		if err != nil {
			return nil, fmt.Errorf("resolve SQLite path: %w", err)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, fmt.Errorf("create SQLite directory: %w", err)
		}
		// Escape the file path separately so reserved characters never become
		// connection options. Apply the recorder's settings on every connection.
		uri := url.URL{
			Scheme: "file", Path: filepath.ToSlash(path),
			RawQuery: "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)",
		}
		dsn = uri.String()
	}
	pool, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open SQLite: %w", err)
	}
	if cfg.Path == ":memory:" {
		// Private in-memory databases are per connection and disappear on close.
		pool.SetMaxOpenConns(1)
		pool.SetMaxIdleConns(1)
	}
	db := bun.NewDB(pool, sqlitedialect.New(), bun.WithDiscardUnknownColumns())
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping SQLite: %w", err)
	}
	return &DB{Operator: Operator{Core: db}, BunDB: db}, nil
}

// RunInTx reuses an active transaction. Only its owner commits or rolls back.
func (op Operator) RunInTx(ctx context.Context, fn func(context.Context, Operator) error) error {
	switch op.Core.(type) {
	case bun.Tx, *bun.Tx:
		return fn(ctx, op)
	}
	return op.Core.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		return fn(ctx, Operator{Core: tx})
	})
}

// Close releases an independently owned pool. Shared pools use CloseDB.
func (db *DB) Close() error {
	if db == nil {
		return nil
	}
	db.closeOnce.Do(func() {
		if db.BunDB != nil {
			db.closeErr = db.BunDB.Close()
		}
	})
	return db.closeErr
}
