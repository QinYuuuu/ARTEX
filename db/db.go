// Package db provides PostgreSQL connections, stores and schema initialization.
package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/artex/config"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
)

type DatabaseDialect string

const DialectPostgres DatabaseDialect = "pg"

// Keep the existing pool limit and leave room for concurrent application instances.
// Schema initialization holds one connection while seeds use another.
const maxOpenConns = 32

type DBConfig struct {
	Dialect DatabaseDialect `json:"dialect"`
	DSN     string          `json:"dsn"`
}

// Operator lets stores use the same query methods with a connection or transaction.
type Operator struct {
	Core bun.IDB
}

// DB owns one PostgreSQL pool shared by Bun and the existing SQL stores.
// Operator supplies the Bun interface used by both connections and transactions.
type DB struct {
	// DB preserves database/sql methods and PostgreSQL $n placeholders for existing stores.
	*sql.DB
	Operator
	BunDB *bun.DB

	pgxPool   *pgxpool.Pool
	closeOnce sync.Once
	closeErr  error
}

var shared struct {
	sync.RWMutex
	db     *DB
	config DBConfig
	ready  bool
}

var (
	ErrDBAlreadyInitialized = errors.New("database already initialized with a different configuration")
	ErrDBUninitialized      = errors.New("database is not initialized")
)

// NewDB opens an independent connection. The caller owns Close; schema and
// business data initialization belong to the stores' migration layer.
func NewDB(ctx context.Context, config DBConfig) (*DB, error) {
	if config.Dialect != DialectPostgres {
		return nil, fmt.Errorf("unsupported database dialect %q", config.Dialect)
	}
	if strings.TrimSpace(config.DSN) == "" {
		return nil, errors.New("database DSN is required")
	}
	poolConfig, err := pgxpool.ParseConfig(config.DSN)
	if err != nil {
		return nil, fmt.Errorf("parse PostgreSQL configuration: %w", err)
	}
	poolConfig.MaxConns = maxOpenConns
	poolConfig.MaxConnLifetime = 30 * time.Minute
	poolConfig.MaxConnIdleTime = 5 * time.Minute
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		return nil, fmt.Errorf("create PostgreSQL pool: %w", err)
	}
	// OpenDBFromPool disables SQL-side idle connections so pgx owns pooling.
	sqlDB := stdlib.OpenDBFromPool(pool)
	bunDB := bun.NewDB(sqlDB, pgdialect.New(), bun.WithDiscardUnknownColumns())
	if err := bunDB.PingContext(ctx); err != nil {
		_ = bunDB.Close()
		pool.Close()
		return nil, fmt.Errorf("ping PostgreSQL: %w", err)
	}
	return &DB{DB: sqlDB, Operator: Operator{Core: bunDB}, BunDB: bunDB, pgxPool: pool}, nil
}

// InitDB opens the shared connection using the resolved startup snapshot.
// MigrateDB must complete before stores can borrow it through GetDB.
// Repeated calls with the same connection configuration reuse the pool.
func InitDB(cfg *config.Config) error {
	if cfg == nil || strings.TrimSpace(cfg.Database.DSN) == "" {
		return errors.New("database configuration: DSN is required")
	}
	config := DBConfig{Dialect: DialectPostgres, DSN: cfg.Database.DSN}
	shared.Lock()
	defer shared.Unlock()
	if shared.db != nil {
		if shared.config != config {
			return ErrDBAlreadyInitialized
		}
		return nil
	}
	slog.Info("database configuration resolved", "source", cfg.DatabaseSource)
	if err := ensureDatabase(config.DSN); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	db, err := NewDB(ctx, config)
	if err != nil {
		return err
	}
	shared.db, shared.config = db, config
	return nil
}

// GetDB returns the shared connection only after MigrateDB has completed.
// Stores borrow this connection; the application owns its CloseDB lifecycle.
func GetDB() *DB {
	shared.RLock()
	defer shared.RUnlock()
	if !shared.ready {
		return nil
	}
	return shared.db
}

// CloseDB is called after users of the shared connection have stopped.
func CloseDB() error {
	shared.Lock()
	defer shared.Unlock()
	if shared.db == nil {
		return nil
	}
	err := shared.db.Close()
	shared.db, shared.config, shared.ready = nil, DBConfig{}, false
	return err
}

func (db *DB) GetPGXPool() (*pgxpool.Pool, bool) {
	return db.pgxPool, db.pgxPool != nil
}

// RunInTx commits on success and rolls back on an error or panic. The callback
// must use its Operator so queries run on the transaction's connection.
// An existing transaction stays under the control of its outer owner.
func (db *DB) RunInTx(ctx context.Context, fn func(context.Context, Operator) error) error {
	switch db.Core.(type) {
	case bun.Tx, *bun.Tx:
		return fn(ctx, db.Operator)
	}
	return db.Core.RunInTx(ctx, &sql.TxOptions{}, func(ctx context.Context, tx bun.Tx) error {
		return fn(ctx, Operator{Core: tx})
	})
}

// Close releases both connection layers and is safe to call repeatedly.
func (db *DB) Close() error {
	if db == nil {
		return nil
	}
	db.closeOnce.Do(func() {
		if db.BunDB != nil {
			db.closeErr = db.BunDB.Close()
		} else if db.DB != nil {
			db.closeErr = db.DB.Close()
		}
		if db.pgxPool != nil {
			db.pgxPool.Close()
		}
	})
	return db.closeErr
}
