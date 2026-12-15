package tasks

import (
	"encoding/json"
	"errors"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"strings"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func registryWithTask(t *testing.T, id string) *mockruntime.MockTaskRegistry {
	t.Helper()
	registry := mockruntime.NewMockTaskRegistry(t)
	registry.EXPECT().Exists(id).Return(true)
	return registry
}

func TestListAggregatesAndLiveHeartbeat(t *testing.T) {
	metrics := mockdb.NewMockTaskStore(t)
	archives := mockdb.NewMockTaskArchiveStore(t)
	metrics.EXPECT().TaskListMetricsAll().Return(map[int64]db.TaskListMetrics{
		70: {Tokens: db.TokenUsage{InputTokens: 10, OutputTokens: 20, CacheReadTokens: 30, CacheWriteTokens: 40}, LastActivity: 10, Goals: db.GoalCounts{Total: 5, Met: 2}, RunningIntents: 3, Findings: db.FindingSeverityCounts{Critical: 1, High: 2, Medium: 3, Low: 4}},
		80: {LastActivity: 30},
	}, nil).Once()
	archives.EXPECT().TaskArchiveBlockers().Return(map[int64]int64{7: 11}, nil).Once()
	input := []taskruntime.TaskSnapshot{{Info: dto.TaskInfo{ID: "7", ExplorationID: 70}}, {Info: dto.TaskInfo{ID: "8", ExplorationID: 80}}}
	registry := mockruntime.NewMockTaskRegistry(t)
	registry.EXPECT().ActiveID().Return("8")
	queries := mockruntime.NewMockTaskReader(t)
	queries.EXPECT().List().Return(input)
	queries.EXPECT().LastActivity("7").Return(20)
	queries.EXPECT().LastActivity("8").Return(20)
	s := &service{tasks: metrics, archives: archives, registry: registry, queries: queries}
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
	require.Equal(t, dto.TaskInfo{ID: "7", ExplorationID: 70}, input[0].Info, "aggregation must not mutate runtime snapshots")
}

func TestListBestEffortAndEmptyArray(t *testing.T) {
	for _, list := range [][]taskruntime.TaskSnapshot{nil, {}, {{Info: dto.TaskInfo{ID: "7"}}}} {
		metrics := mockdb.NewMockTaskStore(t)
		archives := mockdb.NewMockTaskArchiveStore(t)
		metrics.EXPECT().TaskListMetricsAll().Return(nil, errors.New("metrics unavailable")).Once()
		archives.EXPECT().TaskArchiveBlockers().Return(nil, errors.New("archives unavailable")).Once()
		registry := mockruntime.NewMockTaskRegistry(t)
		registry.EXPECT().ActiveID().Return("")
		queries := mockruntime.NewMockTaskReader(t)
		queries.EXPECT().List().Return(list)
		if len(list) > 0 {
			queries.EXPECT().LastActivity("7").Return(42)
		}
		s := &service{tasks: metrics, archives: archives, registry: registry, queries: queries}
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
	queries := mockruntime.NewMockTaskReader(t)
	queries.EXPECT().Get("7").Return(&taskruntime.TaskSnapshot{Info: dto.TaskInfo{ID: "7"}}).Once()
	s := &service{archives: archives, queries: queries}
	out, err := s.Get(t.Context(), "7")
	require.NoError(t, err)
	require.Equal(t, "11", out.ArchiveBlockedBy)
	require.Zero(t, out.Tokens)
	require.Zero(t, out.LastActivity)
	for _, id := range []string{"007", " 7 ", "missing"} {
		queries.EXPECT().Get(id).Return(nil).Once()
		_, err := s.Get(t.Context(), id)
		require.EqualError(t, err, "task not found")
	}
}

func TestMetadataValidation(t *testing.T) {
	blankName := " \t\n "
	tooLongName := strings.Repeat("任", 201)
	for _, tc := range []struct {
		patch   dto.TaskMetadataPatch
		message string
	}{
		{dto.TaskMetadataPatch{}, "至少需要提供 name 或 pinned"},
		{dto.TaskMetadataPatch{Name: &blankName}, "任务名称不能为空"},
		{dto.TaskMetadataPatch{Name: &tooLongName}, "任务名称最多 200 个字符"},
	} {
		s := &service{registry: registryWithTask(t, "7")}
		_, err := s.UpdateMetadata(t.Context(), "7", tc.patch)
		require.EqualError(t, err, tc.message)
		var app *apperrors.Error
		require.ErrorAs(t, err, &app)
		require.Equal(t, apperrors.Invalid, app.Kind)
	}
}

func expectMetadataCommit(t *testing.T, registry *mockruntime.MockTaskRegistry, want *dto.TaskMetadata) *mock.Call {
	t.Helper()
	return registry.EXPECT().CommitMetadata("7", mock.Anything).RunAndReturn(
		func(_ string, commit func() (*dto.TaskMetadata, error)) (bool, error) {
			metadata, err := commit()
			require.Equal(t, want, metadata)
			return metadata != nil, err
		}).Once()
}

func TestMetadataPublishesStoreValuesBeforeSnapshot(t *testing.T) {
	pinnedAt := time.Unix(100, 987654321)
	rawName := "  新名称  "
	trimmedName := "新名称"
	pin, unpin := true, false
	longName := strings.Repeat("任", 200)
	for _, tc := range []struct {
		name     string
		patch    dto.TaskMetadataPatch
		want     db.TaskPatch
		row      db.Task
		metadata dto.TaskMetadata
	}{
		{
			name:     "rename and pin",
			patch:    dto.TaskMetadataPatch{Name: &rawName, Pinned: &pin},
			want:     db.TaskPatch{Name: &trimmedName, Pinned: &pin},
			row:      db.Task{Name: "新名称", PinnedAt: &pinnedAt},
			metadata: dto.TaskMetadata{Name: "新名称", PinnedAt: 100},
		},
		{
			name:     "rename while pinned",
			patch:    dto.TaskMetadataPatch{Name: &longName},
			want:     db.TaskPatch{Name: &longName},
			row:      db.Task{Name: longName, PinnedAt: &pinnedAt},
			metadata: dto.TaskMetadata{Name: longName, PinnedAt: 100},
		},
		{
			name:     "unpin",
			patch:    dto.TaskMetadataPatch{Pinned: &unpin},
			want:     db.TaskPatch{Pinned: &unpin},
			row:      db.Task{Name: "unchanged"},
			metadata: dto.TaskMetadata{Name: "unchanged"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := mockdb.NewMockTaskStore(t)
			registry := mockruntime.NewMockTaskRegistry(t)
			queries := mockruntime.NewMockTaskReader(t)
			after := &taskruntime.TaskSnapshot{Info: dto.TaskInfo{ID: "7"}, Lifecycle: taskruntime.LifecycleSnapshot{Name: tc.row.Name, PinnedAt: tc.metadata.PinnedAt}, Status: "running"}
			mock.InOrder(
				registry.EXPECT().Exists("7").Return(true).Once(),
				expectMetadataCommit(t, registry, &tc.metadata),
				store.EXPECT().UpdateTask(int64(7), tc.want).Return(&tc.row, nil).Once(),
				queries.EXPECT().Get("7").Return(after).Once(),
			)
			s := &service{tasks: store, queries: queries, registry: registry}
			out, err := s.UpdateMetadata(t.Context(), "7", tc.patch)
			require.NoError(t, err)
			require.Equal(t, tc.row.Name, out.Name)
			require.Equal(t, tc.row.PinnedAt != nil, out.Pinned)
			require.Equal(t, "running", out.Status)
		})
	}
}

func TestMetadataMissingAndStorageFailure(t *testing.T) {
	registry := mockruntime.NewMockTaskRegistry(t)
	registry.EXPECT().Exists("missing").Return(false)
	s := &service{registry: registry}
	_, err := s.UpdateMetadata(t.Context(), "missing", dto.TaskMetadataPatch{})
	require.EqualError(t, err, "task not found")

	pinned := false
	patch := dto.TaskMetadataPatch{Pinned: &pinned}
	for _, id := range []string{"bad", "0", "-1"} {
		s := &service{registry: registryWithTask(t, id)}
		_, err := s.UpdateMetadata(t.Context(), id, patch)
		require.EqualError(t, err, "task not found")
	}
	for _, failure := range []error{nil, errors.New("commit failed")} {
		store := mockdb.NewMockTaskStore(t)
		registry := registryWithTask(t, "7")
		expectMetadataCommit(t, registry, nil)
		store.EXPECT().UpdateTask(int64(7), db.TaskPatch{Pinned: patch.Pinned}).Return(nil, failure).Once()
		s := &service{registry: registry, tasks: store}
		out, err := s.UpdateMetadata(t.Context(), "7", patch)
		require.Nil(t, out)
		if failure == nil {
			require.EqualError(t, err, "task not found")
		} else {
			require.ErrorIs(t, err, failure)
		}
	}
}
