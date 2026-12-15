// Package startup prepares and binds application resources. The server owns
// the order of recovery, worker startup and shutdown.
package startup

import (
	"context"
	"fmt"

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
