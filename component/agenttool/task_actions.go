package agenttool

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
	taskscomponent "github.com/Autumn-27/artex/component/tasks"
	"github.com/Autumn-27/artex/config"
)

// Tool assembly precedes task and model publication. Resolve the task
// component on each call after both execution bindings are available.
type taskToolActions struct {
	cfg *config.Config
}

func (a taskToolActions) Launch(ctx context.Context, in dto.TaskSpawn) (string, error) {
	tasks, err := taskscomponent.New(a.cfg)
	if err != nil {
		return "", err
	}
	return tasks.Spawn(ctx, in)
}

func (a taskToolActions) Pause(id string) error {
	tasks, err := taskscomponent.New(a.cfg)
	if err != nil {
		return err
	}
	return tasks.PauseByOrchestrator(id)
}
