package task

import (
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

func TestTaskQuerySnapshotsOwnValuesWithoutServer(t *testing.T) {
	category, profile, active := int64(3), int64(4), int64(5)
	at := time.Unix(1_700_000_000, 123456789)
	lifecycle := LifecycleSnapshot{CategoryID: &category, SourceTaskIDs: []int64{1}, CompanyIDs: []int64{2},
		QueuedAt: at.UnixNano(), CompletedAt: at.Unix(), FirstRunAt: at.Unix(), DeadlineAt: at.Unix()}
	llm := LLMState{ProfileID: &profile, ActiveID: &active, ProfileIDs: []int64{4, 5}, ChainRevision: 6}
	info := dto.TaskInfo{ID: "7", ExplorationID: 70, Description: "description", Goal: "goal", CreatedAt: at.Unix(),
		ParentRef: "1", CoverageEnabled: true, TimeoutSeconds: 300, PlanHeartbeatSeconds: 600}
	handle := NewHandle(info, lifecycle, llm, nil)
	registry := &taskRegistry{}
	registry.Write(func(w Writer) { w.Put(handle) })
	queries := queries{registry: registry}
	before := *queries.Get("7")
	require.Equal(t, info, before.Info)
	require.Equal(t, at.UnixNano(), before.Lifecycle.QueuedAt)
	require.Equal(t, at.Unix(), before.Lifecycle.CompletedAt)
	require.Equal(t, at.Unix(), before.Lifecycle.FirstRunAt)
	require.Equal(t, at.Unix(), before.Lifecycle.DeadlineAt)
	for _, snapshot := range []*TaskSnapshot{queries.Get("7"), &queries.List()[0]} {
		snapshot.Info.Description = "edited"
		*snapshot.Lifecycle.CategoryID, *snapshot.LLM.ProfileID, *snapshot.LLM.ActiveID = 99, 99, 99
		snapshot.Lifecycle.SourceTaskIDs[0], snapshot.Lifecycle.CompanyIDs[0], snapshot.LLM.ProfileIDs[0] = 99, 99, 99
		require.Equal(t, before, *queries.Get("7"))
	}
}
