package sqlite

import (
	"context"
	"fmt"
	"time"

	"github.com/Autumn-27/artex/builder/store/database/sqlite/migrations"
	"github.com/Autumn-27/artex/config"
)

var defaultDB *DB

// Open returns an independently owned database with the traffic index ready.
func Open(ctx context.Context, cfg config.SQLite) (*DB, error) {
	db, err := NewDB(ctx, cfg)
	if err != nil {
		return nil, err
	}
	// Set auto_vacuum before Bun creates its migration history tables.
	if err = db.prepareIndex(ctx); err == nil {
		err = migrations.Migrate(ctx, db.BunDB)
	}
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate SQLite index: %w", err)
	}
	return db, nil
}

// InitDB runs once at startup, before any stores borrow the pool.
func InitDB(cfg config.SQLite) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	db, err := Open(ctx, cfg)
	if err != nil {
		return err
	}
	defaultDB = db
	return nil
}

// GetDB borrows the initialized pool, or returns nil before startup or after shutdown.
func GetDB() *DB {
	return defaultDB
}

// CloseDB is called by the lifecycle owner after all borrowers have stopped.
func CloseDB() error {
	err := defaultDB.Close()
	defaultDB = nil
	return err
}
