package task

import (
	"context"
	"errors"
	"time"

	apperrors "github.com/Autumn-27/artex/common/errors"
)

// drain gives execution, chat and side questions one shared time budget.
type drain struct {
	Chat          ChatTurns
	Runs          *runState
	SideQuestions func(context.Context, string) error
}

func (d drain) Wait(ctx context.Context, id, busyMessage string) error {
	d.Chat.Cancel(id, apperrors.AbortTaskDeleted)
	drainCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := d.waitIdle(drainCtx, id); err != nil {
		return errors.New(busyMessage)
	}
	return d.SideQuestions(drainCtx, id)
}

func (d drain) waitIdle(ctx context.Context, id string) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		busy := d.Chat.Busy(id)
		if d.Runs.InflightCount(id) == 0 && !busy {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
