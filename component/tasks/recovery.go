package tasks

import (
	"slices"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/db"
)

type recovery struct {
	tasks db.TaskStore
}

func NewRecovery() component.TaskRecovery {
	return &recovery{tasks: db.NewTaskStore()}
}

func (s *recovery) ListTasks() ([]dto.TaskInitialState, error) {
	rows, err := s.tasks.ListTasks()
	if err != nil {
		return nil, err
	}
	states := make([]dto.TaskInitialState, len(rows))
	for i, row := range rows {
		states[i] = taskInitialState(row)
	}
	return states, nil
}

func taskInitialState(pt *db.Task) dto.TaskInitialState {
	info := dto.TaskInfo{
		ID: strconv.FormatInt(pt.ID, 10), ExplorationID: pt.ExplorationID,
		Description: pt.Description, Goal: pt.Goal, CreatedAt: pt.CreatedAt.Unix(), ParentRef: pt.ParentRef,
		TimeoutSeconds: pt.TimeoutSeconds, PlanHeartbeatSeconds: pt.PlanHeartbeatSeconds,
		CoverageEnabled: pt.CoverageEnabled,
	}
	lifecycle := dto.TaskLifecycle{
		Name: pt.Name, CategoryID: cloneID(pt.CategoryID), CategoryName: pt.CategoryName,
		PinnedAt: dto.TaskUnixSeconds(pt.PinnedAt),
		Paused:   pt.Paused, Queued: pt.Queued,
		QueuedAt: dto.TaskQueueUnixNano(pt.QueuedAt), QueueMode: pt.QueueMode,
		CompletedAt: dto.TaskUnixSeconds(pt.CompletedAt), Status: pt.Status,
		SourceTaskIDs: slices.Clone(pt.SourceTaskIDs), CompanyIDs: slices.Clone(pt.CompanyIDs),
		FirstRunAt: dto.TaskUnixSeconds(pt.FirstRunAt), DeadlineAt: dto.TaskUnixSeconds(pt.DeadlineAt),
	}
	llm := dto.TaskLLMState{
		ProfileID: cloneID(pt.LLMProfileID), ActiveID: cloneID(pt.ActiveLLMProfileID), ProfileIDs: slices.Clone(pt.LLMProfileIDs),
		ChainRevision: pt.LLMChainRevision, FailoverState: pt.LLMFailoverState, FailoverReason: pt.LLMFailoverReason,
	}
	return dto.TaskInitialState{Info: info, Lifecycle: lifecycle, LLM: llm}
}
