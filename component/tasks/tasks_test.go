package tasks

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	legacy "github.com/Autumn-27/artex/internal/compat/tasks"
	"github.com/stretchr/testify/require"
)

func ptr[T any](v T) *T { return &v }

func TestListAggregatesAndLiveHeartbeat(t *testing.T) {
	metrics := mockdb.NewMockTaskStore(t)
	archives := mockdb.NewMockTaskArchiveStore(t)
	metrics.EXPECT().TaskListMetricsAll().Return(map[int64]db.TaskListMetrics{
		70: {Tokens: db.TokenUsage{InputTokens: 10, OutputTokens: 20, CacheReadTokens: 30, CacheWriteTokens: 40}, LastActivity: 10, Goals: db.GoalCounts{Total: 5, Met: 2}, RunningIntents: 3, Findings: db.FindingSeverityCounts{Critical: 1, High: 2, Medium: 3, Low: 4}},
		80: {LastActivity: 30},
	}, nil).Once()
	archives.EXPECT().TaskArchiveBlockers().Return(map[int64]int64{7: 11}, nil).Once()
	input := []dto.Task{{ID: "7", ExplorationID: 70}, {ID: "8", ExplorationID: 80}}
	s := &service{tasks: metrics, archives: archives, runtime: legacy.Bindings{
		ActiveIDFunc: func() string { return "8" }, ListFunc: func() []dto.Task { return input }, LastActivityFunc: func(string) int64 { return 20 },
	}}
	out, err := s.List(t.Context())
	require.NoError(t, err)
	require.Equal(t, "8", out.Active)
	require.Len(t, out.Tasks, 2)
	first := out.Tasks[0]
	require.Equal(t, "7", first.ID)
	require.Equal(t, "11", first.ArchiveBlockedBy)
	require.EqualValues(t, 20, first.LastActivity)
	require.EqualValues(t, 30, out.Tasks[1].LastActivity)
	require.Equal(t, dto.ExplorationTokenTotal{InputTokens: 10, OutputTokens: 20, CacheReadTokens: 30, CacheWriteTokens: 40}, first.Tokens)
	require.Equal(t, 5, first.GoalsTotal)
	require.Equal(t, 2, first.GoalsMet)
	require.Equal(t, 3, first.InFlight)
	require.Equal(t, dto.TaskFindingSeverity{Critical: 1, High: 2, Medium: 3, Low: 4}, first.Findings)
	require.Empty(t, input[0].ArchiveBlockedBy, "aggregation must not mutate runtime snapshots")
}

func TestListBestEffortAndEmptyArray(t *testing.T) {
	for _, list := range [][]dto.Task{nil, {}, {{ID: "7"}}} {
		metrics := mockdb.NewMockTaskStore(t)
		archives := mockdb.NewMockTaskArchiveStore(t)
		metrics.EXPECT().TaskListMetricsAll().Return(nil, errors.New("metrics unavailable")).Once()
		archives.EXPECT().TaskArchiveBlockers().Return(nil, errors.New("archives unavailable")).Once()
		s := &service{tasks: metrics, archives: archives, runtime: legacy.Bindings{ActiveIDFunc: func() string { return "" }, ListFunc: func() []dto.Task { return list }, LastActivityFunc: func(string) int64 { return 42 }}}
		out, err := s.List(t.Context())
		require.NoError(t, err)
		require.NotNil(t, out.Tasks)
		if len(list) > 0 {
			require.EqualValues(t, 42, out.Tasks[0].LastActivity)
		} else {
			raw, err := json.Marshal(out)
			require.NoError(t, err)
			require.JSONEq(t, `{"tasks":[],"active":""}`, string(raw))
		}
	}
}

func TestGetExactIDAndArchiveBlocker(t *testing.T) {
	archives := mockdb.NewMockTaskArchiveStore(t)
	archives.EXPECT().TaskArchiveBlockers().Return(map[int64]int64{7: 11}, nil).Once()
	s := &service{archives: archives, runtime: legacy.Bindings{GetFunc: func(id string) *dto.Task {
		if id == "7" {
			return &dto.Task{ID: "7"}
		}
		return nil
	}}}
	out, err := s.Get(t.Context(), "7")
	require.NoError(t, err)
	require.Equal(t, "11", out.ArchiveBlockedBy)
	require.Zero(t, out.Tokens)
	require.Zero(t, out.LastActivity)
	for _, id := range []string{"007", " 7 ", "missing"} {
		_, err := s.Get(t.Context(), id)
		require.EqualError(t, err, "task not found")
	}
}

func TestMetadataValidation(t *testing.T) {
	for _, tc := range []struct {
		patch   dto.TaskMetadataPatch
		message string
	}{
		{dto.TaskMetadataPatch{}, "至少需要提供 name 或 pinned"},
		{dto.TaskMetadataPatch{Name: ptr(" \t\n ")}, "任务名称不能为空"},
		{dto.TaskMetadataPatch{Name: ptr(strings.Repeat("任", 201))}, "任务名称最多 200 个字符"},
	} {
		s := &service{runtime: legacy.Bindings{GetFunc: func(string) *dto.Task { return &dto.Task{ID: "7"} }}}
		_, err := s.UpdateMetadata(t.Context(), "7", tc.patch)
		require.EqualError(t, err, tc.message)
		var app *apperrors.Error
		require.ErrorAs(t, err, &app)
		require.Equal(t, apperrors.Invalid, app.Kind)
	}
	for _, patch := range []dto.TaskMetadataPatch{{Name: ptr("  新名称  "), Pinned: ptr(true)}, {Name: ptr(strings.Repeat("任", 200))}, {Pinned: ptr(false)}} {
		original := patch
		var got dto.TaskMetadataPatch
		s := &service{runtime: legacy.Bindings{GetFunc: func(string) *dto.Task { return &dto.Task{ID: "7"} }, UpdateMetadataFunc: func(id string, p dto.TaskMetadataPatch) (*dto.Task, error) {
			require.Equal(t, "7", id)
			got = p
			return &dto.Task{ID: id}, nil
		}}}
		out, err := s.UpdateMetadata(t.Context(), "7", patch)
		require.NoError(t, err)
		require.Equal(t, "7", out.ID)
		require.Equal(t, patch.Pinned, got.Pinned)
		if patch.Name != nil {
			require.Equal(t, strings.TrimSpace(*patch.Name), *got.Name)
		}
		require.Equal(t, original, patch)
	}
}

func TestMetadataMissingAndStorageFailure(t *testing.T) {
	s := &service{runtime: legacy.Bindings{GetFunc: func(string) *dto.Task { return nil }}}
	_, err := s.UpdateMetadata(t.Context(), "missing", dto.TaskMetadataPatch{})
	require.EqualError(t, err, "task not found")
	for _, failure := range []error{nil, errors.New("commit failed")} {
		s.runtime = legacy.Bindings{GetFunc: func(string) *dto.Task { return &dto.Task{ID: "7"} }, UpdateMetadataFunc: func(string, dto.TaskMetadataPatch) (*dto.Task, error) { return nil, failure }}
		_, err := s.UpdateMetadata(t.Context(), "7", dto.TaskMetadataPatch{Pinned: ptr(false)})
		if failure == nil {
			require.EqualError(t, err, "task not found")
		} else {
			require.ErrorIs(t, err, failure)
		}
	}
}
