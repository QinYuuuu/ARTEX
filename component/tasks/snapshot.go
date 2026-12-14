package tasks

import (
	"slices"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

func fromSnapshot(snapshot taskruntime.TaskSnapshot) dto.Task {
	info, lifecycle, llmState := snapshot.Info, snapshot.Lifecycle, snapshot.LLM
	sourceIDs := make([]string, 0, len(lifecycle.SourceTaskIDs))
	for _, id := range lifecycle.SourceTaskIDs {
		sourceIDs = append(sourceIDs, strconv.FormatInt(id, 10))
	}
	return dto.Task{
		ID:                 info.ID,
		ExplorationID:      info.ExplorationID,
		Name:               lifecycle.Name,
		CategoryID:         cloneID(lifecycle.CategoryID),
		CategoryName:       lifecycle.CategoryName,
		Pinned:             lifecycle.PinnedAt > 0,
		PinnedAt:           optionalRFC3339(lifecycle.PinnedAt),
		Description:        info.Description,
		Goal:               info.Goal,
		Status:             snapshot.Status,
		CreatedAt:          time.Unix(info.CreatedAt, 0).Format(time.RFC3339),
		CreatedUnix:        info.CreatedAt,
		CompletedAt:        optionalRFC3339(lifecycle.CompletedAt),
		CompletedUnix:      lifecycle.CompletedAt,
		Paused:             lifecycle.Paused,
		Queued:             lifecycle.Queued,
		LLMProfileID:       cloneID(llmState.ProfileID),
		LLMProfileIDs:      append(make([]int64, 0, len(llmState.ProfileIDs)), llmState.ProfileIDs...),
		ActiveLLMProfileID: cloneID(llmState.ActiveID),
		LLMFailoverState:   llmState.FailoverState,
		LLMFailoverReason:  llmState.FailoverReason,
		SourceTaskIDs:      sourceIDs,
		CompanyIDs:         slices.Clone(lifecycle.CompanyIDs),
		CoverageEnabled:    info.CoverageEnabled,
	}
}

// Both pin and completion timestamps use zero for an unset value.
func optionalRFC3339(unix int64) string {
	if unix == 0 {
		return ""
	}
	return time.Unix(unix, 0).Format(time.RFC3339)
}

func cloneID(value *int64) *int64 {
	if value == nil {
		return nil
	}
	out := *value
	return &out
}
