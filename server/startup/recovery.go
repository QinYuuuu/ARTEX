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

// RecoverTaskArchives preserves the existing best-effort job reset. All file
// recovery steps run even if an earlier one fails; any file failure disables
// the worker. File operations retain their domain-specific implementations.
func RecoverTaskArchives(jobs, staging, restore, deletes func() error) bool {
	if err := jobs(); err != nil {
		slog.Warn("recover archive jobs", "error", err)
	}
	ready := true
	for _, step := range []struct {
		name string
		run  func() error
	}{
		{"staging", staging}, {"restore", restore}, {"deletes", deletes},
	} {
		if err := step.run(); err != nil {
			slog.Error("recover archive files", "step", step.name, "error", err)
			ready = false
		}
	}
	if !ready {
		slog.Error("archive worker disabled: startup recovery incomplete")
	}
	return ready
}
