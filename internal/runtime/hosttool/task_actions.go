package hosttool

import (
	"fmt"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/config"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

// Tools are assembled before publication. Resolve the execution binding only
// on invocation so writes use the application's scheduler and deletion barriers.
type taskBinding struct {
	registry  taskruntime.Registry
	scheduler taskruntime.Scheduler
	models    llmruntime.ModelRuntime
}

func lookupTasks(cfg *config.Config) (taskBinding, error) {
	registry, scheduler, err := taskruntime.LookupExecution(cfg)
	if err != nil {
		return taskBinding{}, err
	}
	models, err := llmruntime.Lookup(cfg)
	if err != nil {
		return taskBinding{}, err
	}
	return taskBinding{registry: registry, scheduler: scheduler, models: models}, nil
}

// spawnTask preserves tool-specific validation order and parent profile inheritance.
// An inherited profile is copied as-is, even when it is no longer available.
func (b taskBinding) spawnTask(spawn dto.TaskSpawn) (string, error) {
	if strings.TrimSpace(spawn.Goal) == "" {
		return "", apperrors.New(apperrors.Invalid, "goal 为必填")
	}
	in, err := taskruntime.PrepareCreation(b.registry, dto.TaskCreate{
		Description:          spawn.Description,
		Goal:                 spawn.Goal,
		SourceTaskIDs:        spawn.SourceTaskIDs,
		TimeoutSeconds:       spawn.TimeoutSeconds,
		PlanHeartbeatSeconds: spawn.PlanHeartbeatSeconds,
		SeedFirstIntent:      &spawn.SeedFirstIntent,
	})
	if err != nil {
		return "", err
	}
	if id := spawn.LLMProfileID; id > 0 {
		if _, ok := b.models.LoadProfileConfig(id); !ok {
			return "", apperrors.New(apperrors.Invalid, fmt.Sprintf("LLM 配置 #%d 不存在或未设置 API Key", id))
		}
		in.Options.LLMProfileIDs = []int64{id}
	} else if spawn.ParentRef != "" {
		if state, ok := b.registry.TaskLLMState(spawn.ParentRef); ok && state.ProfileID != nil {
			in.Options.LLMProfileIDs = []int64{*state.ProfileID}
		}
	}
	in.Spawned, in.ParentRef = true, spawn.ParentRef
	created, err := b.registry.CreateAndLaunch(in)
	if err != nil {
		return "", err
	}
	return created.Info.ID, nil
}
