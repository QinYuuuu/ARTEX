package taskarchive

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestManagementUsesTaskBindingWithoutLegacyWorker(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	release, err := taskruntime.Bind(cfg, taskruntime.NewRegistry(), nil)
	require.NoError(t, err)
	t.Cleanup(release)
	_, signal, err := taskruntime.LookupArchives(cfg)
	require.NoError(t, err)
	for range 2 {
		archives, err := NewManagement(cfg)
		require.NoError(t, err)
		require.Empty(t, signal.Wake())
		// A valid batch wakes the worker even when all items fail validation.
		_, err = archives.QueueBatch(t.Context(), []string{"bad"})
		require.NoError(t, err)
		require.Len(t, signal.Wake(), 1)
		<-signal.Wake()
	}
	release()
	_, err = NewManagement(cfg)
	require.ErrorContains(t, err, "not initialized")
}

func TestManagementQueueErrorMappingAndWakeOrder(t *testing.T) {
	for _, operation := range []string{"queue", "restore", "delete"} {
		for _, failure := range []error{nil, db.ErrTaskArchiveNotFound, db.ErrTaskArchiveIneligible, db.ErrTaskArchiveQueued, fmt.Errorf("%w: task 3", db.ErrTaskArchiveDependent), db.ErrTaskArchiveState, db.ErrTaskArchiveDeleteBlocked, errors.New("storage unavailable")} {
			t.Run(fmt.Sprint(operation, "/", failure), func(t *testing.T) {
				store := mockdb.NewMockTaskArchiveStore(t)
				committed, wakes := false, 0
				s := &management{store: store, notifyWorker: func() {
					require.True(t, committed, "wake only after the store returns successfully")
					wakes++
				}}
				method := map[string]string{"queue": "QueueTaskArchive", "restore": "QueueTaskArchiveRestore", "delete": "QueueTaskArchiveDelete"}[operation]
				store.On(method, int64(11)).Return(&db.TaskArchive{ID: 17, TaskID: 11, State: db.RestoreQueued}, failure).Run(func(mock.Arguments) { committed = failure == nil }).Once()
				var out *dto.TaskArchive
				var err error
				switch operation {
				case "queue":
					out, err = s.Queue(t.Context(), "+0011")
				case "restore":
					out, err = s.Restore(t.Context(), 11)
				case "delete":
					out, err = s.Delete(t.Context(), 11)
				}
				if failure == nil {
					require.NoError(t, err)
					require.EqualValues(t, 17, out.ID)
					require.Equal(t, 1, wakes)
				} else {
					require.Nil(t, out)
					require.Zero(t, wakes)
					require.EqualError(t, err, failure.Error())
					var app *apperrors.Error
					if failure.Error() == "storage unavailable" {
						require.ErrorIs(t, err, failure)
					} else {
						require.ErrorAs(t, err, &app)
						kind := apperrors.Conflict
						if errors.Is(failure, db.ErrTaskArchiveNotFound) {
							kind = apperrors.NotFound
						}
						require.Equal(t, kind, app.Kind)
					}
				}
			})
		}
	}
}

func TestManagementQueryContract(t *testing.T) {
	store := mockdb.NewMockTaskArchiveStore(t)
	s := &management{store: store}
	category := int64(9)
	now := time.Date(2026, 12, 11, 9, 10, 11, 123000, time.FixedZone("CST", 28800))
	record := &db.TaskArchive{ID: 4, TaskID: 7, State: db.ArchiveReady, Phase: "done", Progress: 100, Error: "warning", Warnings: json.RawMessage(`["x"]`), FormatVersion: 3, ArchivePath: "/private/archive", SHA256: "hash", OriginalSize: 50, CompressedSize: 20, TaskName: "name", TaskDescription: "desc", TaskGoal: "goal", OriginalStatus: "paused", CategoryIDSnapshot: &category, CategoryNameSnapshot: "category", SourceTaskIDs: []int64{1, 2}, RemainingTimeoutSeconds: 60, DataCounts: json.RawMessage(`{"tasks":1}`), AggregateStats: json.RawMessage(`{}`), ArchivedAt: &now, RequestedAt: now, CreatedAt: now, UpdatedAt: now}
	store.EXPECT().GetTaskArchive(int64(4)).Return(record, nil).Once()
	out, err := s.Get(t.Context(), 4)
	require.NoError(t, err)
	want, err := json.Marshal(record)
	require.NoError(t, err)
	got, err := json.Marshal(out)
	require.NoError(t, err)
	require.JSONEq(t, string(want), string(got))
	require.NotContains(t, string(got), "/private")
	store.EXPECT().GetTaskArchive(int64(404)).Return(nil, nil).Once()
	_, err = s.Get(t.Context(), 404)
	require.EqualError(t, err, "归档不存在")
	failure := errors.New("read failed")
	store.EXPECT().GetTaskArchive(int64(5)).Return(nil, failure).Once()
	_, err = s.Get(t.Context(), 5)
	require.ErrorIs(t, err, failure)
	for _, rows := range [][]db.TaskArchive{nil, {}, {*record}} {
		page := db.TaskArchivePage{Items: rows, Page: 2, Size: 10, Total: len(rows)}
		store.EXPECT().ListTaskArchives(" query ", " archived ", 2, 10).Return(page, nil).Once()
		out, err := s.List(t.Context(), dto.TaskArchiveQuery{Search: " query ", State: " archived ", Page: 2, Size: 10})
		require.NoError(t, err)
		want, _ := json.Marshal(page)
		got, _ := json.Marshal(out)
		require.JSONEq(t, string(want), string(got))
	}
	store.EXPECT().ListTaskArchives("", "", 0, 0).Return(db.TaskArchivePage{}, failure).Once()
	_, err = s.List(t.Context(), dto.TaskArchiveQuery{})
	require.ErrorIs(t, err, failure)
}

func TestManagementQueueBatchOrderAndPartialFailure(t *testing.T) {
	store := mockdb.NewMockTaskArchiveStore(t)
	registry := mockruntime.NewMockTaskRegistry(t)
	registry.EXPECT().TaskSources("1").Return(nil).Once()
	registry.EXPECT().TaskSources("2").Return([]int64{1, 99}).Once()
	var calls []int64
	wakes := 0
	s := &management{store: store, registry: registry, notifyWorker: func() { require.Equal(t, []int64{2, 1}, calls); wakes++ }}
	store.EXPECT().QueueTaskArchive(int64(2)).Run(func(id int64) { calls = append(calls, id) }).Return(&db.TaskArchive{ID: 12}, nil).Once()
	store.EXPECT().QueueTaskArchive(int64(1)).Run(func(id int64) { calls = append(calls, id) }).Return(nil, db.ErrTaskArchiveDependent).Once()
	out, err := s.QueueBatch(t.Context(), []string{" 01 ", "bad", "+1", "02", "bad"})
	require.NoError(t, err)
	require.Equal(t, []dto.TaskArchiveBatchItem{{ID: "bad", Error: "任务 id 无效"}, {ID: "2", OK: true, Queued: true, Archive: 12}, {ID: "1", Error: db.ErrTaskArchiveDependent.Error()}}, out.Items)
	require.Equal(t, 1, wakes)
}

func TestManagementColdBatchOrderAndLookupFailures(t *testing.T) {
	for _, restore := range []bool{true, false} {
		t.Run(fmt.Sprint(restore), func(t *testing.T) {
			store := mockdb.NewMockTaskArchiveStore(t)
			store.EXPECT().GetTaskArchive(int64(12)).Return(&db.TaskArchive{TaskID: 2, SourceTaskIDs: []int64{1}}, nil).Once()
			store.EXPECT().GetTaskArchive(int64(11)).Return(&db.TaskArchive{TaskID: 1}, nil).Once()
			store.EXPECT().GetTaskArchive(int64(99)).Return(nil, errors.New("lookup failed")).Once()
			var calls []int64
			wakes := 0
			order := []int64{12, 11, 99}
			method := "QueueTaskArchiveDelete"
			if restore {
				order = []int64{11, 12, 99}
				method = "QueueTaskArchiveRestore"
			}
			s := &management{store: store, notifyWorker: func() { require.Equal(t, order, calls); wakes++ }}
			for _, id := range []int64{11, 12, 99} {
				var failure error
				if id == 99 {
					failure = db.ErrTaskArchiveState
				}
				store.On(method, id).Return(&db.TaskArchive{ID: id}, failure).Run(func(args mock.Arguments) { calls = append(calls, args.Get(0).(int64)) }).Once()
			}
			var out dto.TaskArchiveBatch
			var err error
			if restore {
				out, err = s.RestoreBatch(t.Context(), []int64{12, 11, 12, 99})
			} else {
				out, err = s.DeleteBatch(t.Context(), []int64{12, 11, 12, 99})
			}
			require.NoError(t, err)
			require.Len(t, out.Items, 3)
			for i, id := range order {
				require.Equal(t, strconv.FormatInt(id, 10), out.Items[i].ID)
				require.Equal(t, id, out.Items[i].Archive)
			}
			require.True(t, out.Items[0].OK)
			require.False(t, out.Items[2].OK)
			require.Equal(t, db.ErrTaskArchiveState.Error(), out.Items[2].Error)
			require.Equal(t, 1, wakes)
		})
	}
}

func TestManagementBatchValidation(t *testing.T) {
	s := &management{store: mockdb.NewMockTaskArchiveStore(t)}
	for _, id := range []string{"", "0", "-1", " 1 ", "bad", "9223372036854775808"} {
		_, err := s.Queue(t.Context(), id)
		require.EqualError(t, err, "任务 id 无效")
	}
	_, err := s.QueueBatch(t.Context(), nil)
	require.EqualError(t, err, "task_ids 不能为空")
	ids := make([]string, 101)
	for i := range ids {
		ids[i] = strconv.Itoa(i + 1)
	}
	_, err = s.QueueBatch(t.Context(), ids)
	require.EqualError(t, err, "一次最多处理 100 个任务")
	for _, in := range [][]int64{nil, {0}, {-1}, make([]int64, 101)} {
		_, err := s.RestoreBatch(t.Context(), in)
		var app *apperrors.Error
		require.ErrorAs(t, err, &app)
		require.Equal(t, apperrors.Invalid, app.Kind)
		_, err = s.DeleteBatch(t.Context(), in)
		require.ErrorAs(t, err, &app)
		require.Equal(t, apperrors.Invalid, app.Kind)
	}
	// Live task limits apply after de-duplication; cold archive limits apply before it.
	store := mockdb.NewMockTaskArchiveStore(t)
	wakes := 0
	registry := mockruntime.NewMockTaskRegistry(t)
	registry.EXPECT().TaskSources("1").Return(nil).Once()
	s = &management{store: store, registry: registry, notifyWorker: func() { wakes++ }}
	for i := range ids {
		ids[i] = "1"
	}
	store.EXPECT().QueueTaskArchive(int64(1)).Return(&db.TaskArchive{ID: 11}, nil).Once()
	out, err := s.QueueBatch(t.Context(), ids)
	require.NoError(t, err)
	require.Len(t, out.Items, 1)
	_, err = s.QueueBatch(t.Context(), []string{"bad"})
	require.NoError(t, err)
	require.Equal(t, 2, wakes, "valid batch requests wake even if every item fails")
}

func TestArchiveOrderingCycleFallback(t *testing.T) {
	sources := map[string][]string{"1": {"2"}, "2": {"1"}}
	for _, restore := range []bool{false, true} {
		require.Equal(t, []string{"3", "2", "1"}, topoTaskIDs([]string{"2", "1", "3"}, sources, restore))
	}
}
