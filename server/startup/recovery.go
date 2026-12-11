// Package startup contains synchronous, one-time application preparation.
// Call it before starting workers or accepting requests, never from constructors
// of ordinary handlers, components or stores.
package startup

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/Autumn-27/artex/db"
)

func RecoverInterruptedRetests(ctx context.Context) error {
	store := db.NewFindingRetestStore()
	if store == nil {
		return db.ErrDBUninitialized
	}
	if err := store.RecoverInterruptedRetests(ctx); err != nil {
		return fmt.Errorf("recover finding retests: %w", err)
	}
	return nil
}

func RecoverSideRequests(ctx context.Context, pg *db.DB) {
	if err := pg.InterruptSideRequests(ctx); err != nil {
		slog.Warn("recover side requests", "error", err)
	}
}
