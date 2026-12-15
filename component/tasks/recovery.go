package tasks

import (
	"slices"
	"strconv"
	"time"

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

// unixOrZero returns t's unix seconds, or 0 when the time is nil.
func unixOrZero(t *time.Time) int64 {
	if t == nil {
		return 0
	}
	return t.Unix()
}

func unixNanoOrZero(t *time.Time) int64 {
	if t == nil {
		return 0
	}
	return t.UnixNano()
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
		PinnedAt: unixOrZero(pt.PinnedAt),
		Paused:   pt.Paused, Queued: pt.Queued,
		QueuedAt: unixNanoOrZero(pt.QueuedAt), QueueMode: pt.QueueMode,
		CompletedAt: unixOrZero(pt.CompletedAt), Status: pt.Status,
		SourceTaskIDs: slices.Clone(pt.SourceTaskIDs), CompanyIDs: slices.Clone(pt.CompanyIDs),
		FirstRunAt: unixOrZero(pt.FirstRunAt), DeadlineAt: unixOrZero(pt.DeadlineAt),
	}
	llm := dto.TaskLLMState{
		ProfileID: cloneID(pt.LLMProfileID), ActiveID: cloneID(pt.ActiveLLMProfileID), ProfileIDs: slices.Clone(pt.LLMProfileIDs),
		ChainRevision: pt.LLMChainRevision, FailoverState: pt.LLMFailoverState, FailoverReason: pt.LLMFailoverReason,
	}
	return dto.TaskInitialState{Info: info, Lifecycle: lifecycle, LLM: llm}
}
