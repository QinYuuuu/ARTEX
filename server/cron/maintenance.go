package cron

import (
	"context"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	updateruntime "github.com/Autumn-27/artex/internal/runtime/update"
	"github.com/Autumn-27/artex/selfupdate"
)

// StartMaintenance uses a separate lifetime so shutdown can stop HTTP before
// cancelling updates, as required by the updater's file replacement protocol.
func StartMaintenance(ctx context.Context, boot dto.UpdateBootState) func() {
	var jobs Manager
	jobs.Start(ctx, "updates", func(ctx context.Context) func() { return updateruntime.Start(ctx, boot) })
	jobs.Go(ctx, "update-settle", func(ctx context.Context) {
		timer := time.NewTimer(selfupdate.SettleDelay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
		case <-timer.C:
			if ctx.Err() == nil {
				selfupdate.Settle()
			}
		}
	})
	return jobs.Stop
}
