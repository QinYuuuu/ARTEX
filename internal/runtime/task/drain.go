package task

import (
	"context"
	"errors"
	"time"

	apperrors "github.com/Autumn-27/artex/common/errors"
)

// ChatTurns keeps a cancelled turn busy until its final writes finish.
type ChatTurns interface {
	Busy(string) bool
	Cancel(string, error) bool
}

// Drain gives execution, chat and side questions one shared time budget.
type Drain struct {
	Chat          ChatTurns
	Runs          *Runs
	SideQuestions func(context.Context, string) error
}

func (d Drain) Wait(ctx context.Context, id, busyMessage string) error {
	d.Chat.Cancel(id, apperrors.AbortTaskDeleted)
	drainCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := d.waitIdle(drainCtx, id); err != nil {
		return errors.New(busyMessage)
	}
	return d.SideQuestions(drainCtx, id)
}

func (d Drain) waitIdle(ctx context.Context, id string) error {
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
