package server

import (
	"strconv"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

// taskToolActions is the boundary between task tools and live execution handles.
type taskToolActions struct{ tasks *TaskCoordinator }

func (a taskToolActions) ToolSet(t taskruntime.Handle) *agent.ToolSet {
	tools := agent.NewToolSet(a.tasks.pg.Exploration(t.Info().ExplorationID), "orchestrator")
	if assets := a.tasks.assets; assets != nil {
		tools.SetAssetStore(assets, assets.Companies())
	}
	tools.SetNotify(t.Notify)
	tools.SetNotifyHint(t.NotifyHint)
	return tools
}

func (a taskToolActions) ProfileAvailable(id int64) bool {
	_, ok := a.tasks.modelRuntime().LoadProfileConfig(id)
	return ok
}

func (a taskToolActions) Launch(description, goal, parent string, opts db.TaskCreateOptions, first bool) (string, error) {
	s := a.tasks
	t, err := s.createTaskWithParent(description, goal, parent, opts)
	if err != nil {
		return "", err
	}
	if parent != "" {
		// Parent persistence remains best effort after task creation.
		if id, err := strconv.ParseInt(t.TaskID(), 10, 64); err == nil {
			_ = s.taskStore.SetParentRef(id, parent)
		}
	}
	s.taskAdmission().Launch(s.engine, t, description+" "+goal, first)
	return t.TaskID(), nil
}

func (a taskToolActions) Pause(id string) error {
	s := a.tasks
	exec := s.taskExecution(s.ctx)
	_, err := taskruntime.PauseTask(s.taskRegistry(), &exec, id, taskruntime.PauseByOrchestrator)
	return err
}
