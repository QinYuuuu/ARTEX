package tasks

import (
	"context"
	"errors"
	"testing"
	"time"

	mockfiles "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/file/task"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

const deleteBusy = "任务仍有运行中的 Agent，删除已取消"

func TestDeleteAdmission(t *testing.T) {
	for _, tc := range []struct {
		name      string
		duplicate bool
		message   string
	}{
		{"duplicate", true, "任务正在删除"},
		{"busy", false, deleteBusy},
		{"side", false, "side failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			scheduler := mockruntime.NewMockTaskScheduler(t)
			engine := mockruntime.NewMockEngine(t)
			side := mockruntime.NewMockSideRuntime(t)
			s := &service{scheduler: scheduler, engine: engine, side: side}
			begin := scheduler.EXPECT().BeginDelete("7").Return(!tc.duplicate).Once()
			if !tc.duplicate {
				var shared context.Context
				var busy error
				if tc.name == "busy" {
					busy = errors.New(tc.message)
				}
				calls := []*mock.Call{begin, engine.EXPECT().DrainTask(mock.Anything, "7", deleteBusy).Run(func(ctx context.Context, _ string, _ string) {
					shared = ctx
					deadline, ok := ctx.Deadline()
					require.True(t, ok)
					require.InDelta(t, 10, time.Until(deadline).Seconds(), 0.5)
				}).Return(busy).Once()}
				if tc.name == "side" {
					calls = append(calls, side.EXPECT().DrainTask(mock.Anything, "7").Run(func(ctx context.Context, _ string) {
						require.Same(t, shared, ctx)
					}).Return(errors.New(tc.message)).Once())
				}
				mock.InOrder(append(calls, scheduler.EXPECT().AbortDelete("7").Once())...)
			}
			out, err := s.Delete(ctx, "7", dto.TaskDeleteOptions{})
			require.Equal(t, apperrors.New(apperrors.Conflict, tc.message), err)
			require.Zero(t, out)
		})
	}
}

func TestDeleteAlreadyRemovedTask(t *testing.T) {
	ctx := t.Context()
	side := mockruntime.NewMockSideRuntime(t)
	registry := mockruntime.NewMockTaskRegistry(t)
	scheduler := mockruntime.NewMockTaskScheduler(t)
	engine := mockruntime.NewMockEngine(t)
	store := mockdb.NewMockTaskStore(t)
	s := &service{
		side: side, registry: registry, scheduler: scheduler, engine: engine, tasks: store,
	}
	mock.InOrder(
		scheduler.EXPECT().BeginDelete("7").Return(true).Once(),
		engine.EXPECT().DrainTask(mock.Anything, "7", deleteBusy).Return(nil).Once(),
		side.EXPECT().DrainTask(mock.Anything, "7").Return(nil).Once(),
		store.EXPECT().GetTask(int64(7)).Return(nil, nil).Once(),
		registry.EXPECT().Forget("7", int64(7)).Once(),
		engine.EXPECT().StopTask("7").Once(),
	)
	out, err := s.Delete(ctx, "7", dto.TaskDeleteOptions{DeleteFiles: true, DeleteTraffic: true})
	require.NoError(t, err)
	require.Equal(t, dto.TaskDeleteResult{Deleted: "7"}, out)
}

func TestDeleteTaskDataWithoutRecorder(t *testing.T) {
	store := mockdb.NewMockTaskStore(t)
	s := &service{tasks: store}
	noPrepare := mock.MatchedBy(func(prepare func(db.TaskDeletePreparation) error) bool {
		return prepare == nil
	})
	mock.InOrder(
		store.EXPECT().GetTask(int64(7)).Return(&db.Task{}, nil).Once(),
		store.EXPECT().DeleteTaskCascadePrepared(int64(7), false, false, false, noPrepare).
			Return(db.TaskDeleteResult{}, nil).Once(),
	)
	out, err := s.deleteTaskData("7", 7, dto.TaskDeleteOptions{DeleteTraffic: true})
	require.NoError(t, err)
	require.Equal(t, dto.TaskDeleteResult{Deleted: "7"}, out)
}

func TestDeleteFileStageFailureStopsBeforeCascade(t *testing.T) {
	store := mockdb.NewMockTaskStore(t)
	files := mockfiles.NewMockStore(t)
	s := &service{tasks: store, files: files}
	failure := errors.New("cannot stage task files")
	mock.InOrder(
		store.EXPECT().GetTask(int64(7)).Return(&db.Task{ExplorationID: 12}, nil).Once(),
		files.EXPECT().StageDelete("7", int64(12)).Return(nil, failure).Once(),
	)
	_, err := s.deleteTaskData("7", 7, dto.TaskDeleteOptions{DeleteFiles: true})
	require.ErrorIs(t, err, failure)
}

func TestDeleteLifecycle(t *testing.T) {
	failure := errors.New("storage failed")
	restoreErr := errors.New("restore failed")
	for _, tc := range []struct {
		name                            string
		storeErr, rollbackErr, purgeErr error
	}{
		{name: "rollback", storeErr: failure},
		{name: "rollback failure", storeErr: failure, rollbackErr: restoreErr},
		{name: "success"},
		{name: "cleanup warning", purgeErr: errors.New("purge failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			side := mockruntime.NewMockSideRuntime(t)
			registry := mockruntime.NewMockTaskRegistry(t)
			scheduler := mockruntime.NewMockTaskScheduler(t)
			engine := mockruntime.NewMockEngine(t)
			store := mockdb.NewMockTaskStore(t)
			files := mockfiles.NewMockStore(t)
			fileStage := mockfiles.NewMockDeleteStage(t)
			recorder := mockruntime.NewMockTrafficRecorder(t)
			trafficStage := mockruntime.NewMockTrafficDeleteStage(t)
			s := &service{
				side: side, registry: registry, scheduler: scheduler, engine: engine, tasks: store,
				files: files, recorder: recorder,
			}
			opts := dto.TaskDeleteOptions{DeleteFiles: true, DeleteTraffic: true, DeleteAssets: true, DeleteLLMRecords: true}
			hosts := []string{"example.org"}
			cascade := store.EXPECT().DeleteTaskCascadePrepared(int64(7), true, false, true, mock.Anything).
				Run(func(_ int64, _, _, _ bool, prepare func(db.TaskDeletePreparation) error) {
					require.NotNil(t, prepare)
					require.NoError(t, prepare(db.TaskDeletePreparation{TrafficHosts: hosts}))
				}).Return(db.TaskDeleteResult{AssetsDeleted: 1, AssetsDetached: 2, LLMRecordsDeleted: 3}, tc.storeErr).Once()
			calls := []*mock.Call{
				scheduler.EXPECT().BeginDelete("7").Return(true).Once(),
				engine.EXPECT().DrainTask(mock.Anything, "7", deleteBusy).Return(nil).Once(),
				side.EXPECT().DrainTask(mock.Anything, "7").Return(nil).Once(),
				store.EXPECT().GetTask(int64(7)).Return(&db.Task{ExplorationID: 12}, nil).Once(),
				files.EXPECT().StageDelete("7", int64(12)).Return(fileStage, nil).Once(),
				fileStage.EXPECT().Deleted().Return(true).Once(),
				cascade,
				recorder.EXPECT().StageDeleteHostsExact(hosts).Return(trafficStage, nil).Once(),
				trafficStage.EXPECT().Deleted().Return(4).Once(),
			}
			if tc.storeErr != nil {
				calls = append(calls, trafficStage.EXPECT().Rollback().Return(tc.rollbackErr).Once(),
					fileStage.EXPECT().Rollback().Return(nil).Once(),
					scheduler.EXPECT().AbortDelete("7").Once())
			} else {
				calls = append(calls, trafficStage.EXPECT().Commit().Return(tc.purgeErr).Once(),
					fileStage.EXPECT().Commit().Return(nil).Once(),
					registry.EXPECT().Forget("7", int64(7)).Once(), engine.EXPECT().StopTask("7").Once())
			}
			mock.InOrder(calls...)
			out, err := s.Delete(ctx, "7", opts)
			if tc.storeErr != nil {
				require.ErrorIs(t, err, tc.storeErr)
				if tc.rollbackErr != nil {
					require.ErrorIs(t, err, tc.rollbackErr)
				}
				require.Zero(t, out)
				return
			}
			require.NoError(t, err)
			want := dto.TaskDeleteResult{Deleted: "7", FilesDeleted: true, AssetsDeleted: 1, AssetsDetached: 2, LLMRecordsDeleted: 3, TrafficDeleted: 4}
			if tc.purgeErr != nil {
				want.CleanupWarning = "task deletion committed; external cleanup incomplete: finalize traffic deletion: purge failed"
			}
			require.Equal(t, want, out)
		})
	}
}
