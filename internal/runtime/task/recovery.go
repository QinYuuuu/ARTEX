package task

import (
	"slices"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
)

// initialState detaches the committed row for both creation and recovery.
func initialState(pt *db.Task) dto.TaskInitialState {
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
	return dto.TaskInitialState{Info: info, Lifecycle: lifecycle, LLM: ModelState(pt)}
}

func cloneID(value *int64) *int64 {
	if value == nil {
		return nil
	}
	out := *value
	return &out
}
