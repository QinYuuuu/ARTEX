package tasks

import (
	"errors"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestDeleteLifecycle(t *testing.T) {
	failure := errors.New("storage failed")
	warning := &apperrors.TaskDeleteCommittedError{Cause: errors.New("purge failed")}
	const busy = "任务仍有运行中的 Agent，删除已取消"
	for _, tc := range []struct {
		name                        string
		duplicate                   bool
		drainErr, storeErr, wantErr error
	}{
		{name: "duplicate", duplicate: true, wantErr: apperrors.New(apperrors.Conflict, "任务正在删除")},
		{name: "busy", drainErr: errors.New(busy), wantErr: apperrors.New(apperrors.Conflict, busy)},
		{name: "side", drainErr: errors.New("side failed"), wantErr: apperrors.New(apperrors.Conflict, "side failed")},
		{name: "rollback", storeErr: failure, wantErr: failure},
		{name: "success"},
		{name: "cleanup warning", storeErr: warning},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			registry := mockruntime.NewMockTaskRegistry(t)
			scheduler := mockruntime.NewMockTaskScheduler(t)
			engine := mockruntime.NewMockEngine(t)
			deletion := mockcomponent.NewMockTaskDeletion(t)
			s := &service{registry: registry, scheduler: scheduler, engine: engine, deletion: deletion}
			opts := dto.TaskDeleteOptions{DeleteFiles: true}
			want := dto.TaskDeleteResult{Deleted: "7", FilesDeleted: true, AssetsDetached: 2}
			calls := []*mock.Call{scheduler.EXPECT().BeginDelete("7").Return(!tc.duplicate).Once()}
			if !tc.duplicate {
				calls = append(calls, engine.EXPECT().DrainTask(ctx, "7", busy).Return(tc.drainErr).Once())
				if tc.drainErr == nil {
					calls = append(calls, deletion.EXPECT().Delete("7", opts).Return(want, tc.storeErr).Once())
				}
				if tc.wantErr != nil {
					calls = append(calls, scheduler.EXPECT().AbortDelete("7").Once())
				} else {
					calls = append(calls, registry.EXPECT().Forget("7", int64(7)).Once(), engine.EXPECT().StopTask("7").Once())
				}
			}
			mock.InOrder(calls...)
			out, err := s.Delete(ctx, "7", opts)
			require.Equal(t, tc.wantErr, err)
			if tc.wantErr != nil {
				require.Zero(t, out)
				return
			}
			if tc.storeErr != nil {
				want.CleanupWarning = warning.Error()
			}
			require.Equal(t, want, out)
		})
	}
}
