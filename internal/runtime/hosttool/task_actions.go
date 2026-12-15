package hosttool

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
	taskscomponent "github.com/Autumn-27/artex/component/tasks"
	"github.com/Autumn-27/artex/config"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

// taskToolActions is the boundary between task tools and live execution handles.
type taskToolActions struct {
	registry *taskruntime.Registry
	cfg      *config.Config
}

func (a taskToolActions) Launch(ctx context.Context, in dto.TaskSpawn) (string, error) {
	tasks, err := taskscomponent.New(a.cfg)
	if err != nil {
		return "", err
	}
	return tasks.Spawn(ctx, in)
}

func (a taskToolActions) Pause(id string) error {
	_, err := a.registry.PauseTaskWithCause(id, taskruntime.PauseByOrchestrator)
	return err
}
