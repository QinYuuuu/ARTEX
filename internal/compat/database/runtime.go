// Package database borrows the legacy owner's initialized PostgreSQL connection
// until startup and shutdown migrate to the shared db lifecycle.
package database

import (
	"errors"
	"sync"

	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
)

type entry struct{ db *db.DB }

var connections sync.Map

// Register publishes an existing connection after initialization. The owner must
// release this binding before closing its pool. A nil pool retains HTTP 503 behavior.
func Register(cfg *config.Config, pg *db.DB) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("database runtime ID is required")
	}
	id := cfg.RuntimeID
	value := &entry{db: pg}
	if _, loaded := connections.LoadOrStore(id, value); loaded {
		return nil, errors.New("database runtime is already registered")
	}
	return func() { connections.CompareAndDelete(id, value) }, nil
}

// Get only looks up a published connection; it never opens or closes a pool.
func Get(cfg *config.Config) (*db.DB, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("database runtime ID is required")
	}
	value, ok := connections.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("database runtime is not initialized")
	}
	return value.(*entry).db, nil
}
