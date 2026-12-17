package tasks

import (
	"encoding/json"
	"errors"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"strings"
	"testing"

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
	registry.EXPECT().List().Return(input)
	registry.EXPECT().LastActivity("7").Return(20)
	registry.EXPECT().LastActivity("8").Return(20)
	s := &service{tasks: metrics, archives: archives, registry: registry}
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
		registry.EXPECT().List().Return(list)
		if len(list) > 0 {
			registry.EXPECT().LastActivity("7").Return(42)
		}
		s := &service{tasks: metrics, archives: archives, registry: registry}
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
	registry := mockruntime.NewMockTaskRegistry(t)
	registry.EXPECT().Get("7").Return(&taskruntime.TaskSnapshot{Info: dto.TaskInfo{ID: "7"}}).Once()
	s := &service{archives: archives, registry: registry}
	out, err := s.Get(t.Context(), "7")
	require.NoError(t, err)
	require.Equal(t, "11", out.ArchiveBlockedBy)
	require.Zero(t, out.Tokens)
	require.Zero(t, out.LastActivity)
	for _, id := range []string{"007", " 7 ", "missing"} {
		registry.EXPECT().Get(id).Return(nil).Once()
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

func TestMetadataSubmitsNormalizedPatchBeforeSnapshot(t *testing.T) {
	rawName := "  新名称  "
	trimmedName := "新名称"
	pin, unpin := true, false
	longName := strings.Repeat("任", 200)
	for _, tc := range []struct {
		name     string
		patch    dto.TaskMetadataPatch
		want     dto.TaskMetadataPatch
		metadata dto.TaskMetadata
	}{
		{
			name:     "rename and pin",
			patch:    dto.TaskMetadataPatch{Name: &rawName, Pinned: &pin},
			want:     dto.TaskMetadataPatch{Name: &trimmedName, Pinned: &pin},
			metadata: dto.TaskMetadata{Name: "新名称", PinnedAt: 100},
		},
		{
			name:     "rename while pinned",
			patch:    dto.TaskMetadataPatch{Name: &longName},
			want:     dto.TaskMetadataPatch{Name: &longName},
			metadata: dto.TaskMetadata{Name: longName, PinnedAt: 100},
		},
		{
			name:     "unpin",
			patch:    dto.TaskMetadataPatch{Pinned: &unpin},
			want:     dto.TaskMetadataPatch{Pinned: &unpin},
			metadata: dto.TaskMetadata{Name: "unchanged"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry := mockruntime.NewMockTaskRegistry(t)
			after := &taskruntime.TaskSnapshot{Info: dto.TaskInfo{ID: "7"}, Lifecycle: taskruntime.LifecycleSnapshot{Name: tc.metadata.Name, PinnedAt: tc.metadata.PinnedAt}, Status: "running"}
			mock.InOrder(
				registry.EXPECT().Exists("7").Return(true).Once(),
				registry.EXPECT().CommitMetadata("7", tc.want).Return(true, nil).Once(),
				registry.EXPECT().Get("7").Return(after).Once(),
			)
			s := &service{registry: registry}
			out, err := s.UpdateMetadata(t.Context(), "7", tc.patch)
			require.NoError(t, err)
			require.Equal(t, tc.metadata.Name, out.Name)
			require.Equal(t, tc.metadata.PinnedAt != 0, out.Pinned)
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
	for _, failure := range []error{nil, errors.New("commit failed")} {
		registry := registryWithTask(t, "7")
		registry.EXPECT().CommitMetadata("7", patch).Return(false, failure).Once()
		s := &service{registry: registry}
		out, err := s.UpdateMetadata(t.Context(), "7", patch)
		require.Nil(t, out)
		if failure == nil {
			require.EqualError(t, err, "task not found")
		} else {
			require.ErrorIs(t, err, failure)
		}
	}
}

// Each write must release its own registration before the next write starts,
// including returns after validation and store errors.
func admittingEngine(t *testing.T, calls int) *mockruntime.MockEngine {
	t.Helper()
	engine := mockruntime.NewMockEngine(t)
	active := false
	engine.EXPECT().BeginOperation("7").RunAndReturn(func(string) (func(), bool) {
		require.False(t, active)
		active = true
		return func() {
			require.True(t, active)
			active = false
		}, true
	}).Times(calls)
	t.Cleanup(func() { require.False(t, active) })
	return engine
}

func TestMissingTaskRejectsWritesBeforeAdmission(t *testing.T) {
	registry := mockruntime.NewMockTaskRegistry(t)
	registry.EXPECT().Exists("7").Return(false).Times(7)
	s := &service{registry: registry, engine: mockruntime.NewMockEngine(t)}
	want := apperrors.New(apperrors.NotFound, "task not found")
	_, err := s.ControlIntent(t.Context(), "7", 9, dto.IntentControlInput{})
	require.Equal(t, want, err)
	_, err = s.AddGoal(t.Context(), "7", dto.GoalInput{})
	require.Equal(t, want, err)
	_, err = s.EditGoal(t.Context(), "7", 9, dto.GoalInput{})
	require.Equal(t, want, err)
	require.Equal(t, want, s.DeleteGoal(t.Context(), "7", 9))
	_, err = s.AddConstraint(t.Context(), "7", dto.ConstraintInput{})
	require.Equal(t, want, err)
	_, err = s.EditConstraint(t.Context(), "7", 9, dto.ConstraintInput{})
	require.Equal(t, want, err)
	require.Equal(t, want, s.DeleteConstraint(t.Context(), "7", 9))
}
