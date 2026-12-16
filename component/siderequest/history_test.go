package siderequest

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestHistoryPaginationAndSnapshot(t *testing.T) {
	modelErr := errors.New("模型配置已删除或变化，请先运行主 Agent 更新上下文")
	for _, tc := range []struct {
		name     string
		count    int
		snapshot bool
		modelErr error
	}{
		{name: "nil history", count: -1},
		{name: "empty history"},
		{name: "full last page", count: 20},
		{name: "next page", count: 21},
		{name: "available snapshot", count: 1, snapshot: true},
		{name: "unavailable snapshot", count: 21, snapshot: true, modelErr: modelErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			prepared := dto.SideRequestContext{Parent: dto.SideQuestionParent{ConversationID: 7}}
			if tc.snapshot {
				prepared.Snapshot = &dto.SideQuestionSnapshot{
					CapturedAt: time.Unix(123, 0), Model: dto.SideQuestionModel{ProfileID: 9, Model: "fixture"},
				}
			}
			var rows []dto.SideRequest
			if tc.count >= 0 {
				rows = make([]dto.SideRequest, tc.count)
			}
			for i := range rows {
				rows[i] = dto.SideRequest{ID: fmt.Sprint(99 - i), Ordinal: int64(99 - i)}
			}
			current := &dto.SideRequest{ID: "running", Status: "running"}
			var calls []string
			store := mockdb.NewMockSideRequestStore(t)
			store.EXPECT().History(mock.Anything, mock.Anything, mock.Anything, mock.Anything).RunAndReturn(func(gotCtx context.Context, key string, before int64, limit int) ([]dto.SideRequest, error) {
				calls = append(calls, "history")
				require.Same(t, ctx, gotCtx)
				require.Equal(t, "conv-7", key)
				require.EqualValues(t, 100, before)
				require.Equal(t, 21, limit)
				return rows, nil
			}).Once()
			store.EXPECT().Current(mock.Anything, mock.Anything).RunAndReturn(func(gotCtx context.Context, key string) (*dto.SideRequest, error) {
				calls = append(calls, "current")
				require.Same(t, ctx, gotCtx)
				require.Equal(t, "conv-7", key)
				return current, nil
			}).Once()
			runs := mockruntime.NewMockSideRuntime(t)
			if tc.snapshot {
				runs.EXPECT().CheckModel(prepared.Snapshot.Model).Run(func(dto.SideQuestionModel) { calls = append(calls, "model") }).Return(tc.modelErr).Once()
			}
			s := &service{runs: runs, store: store}
			out, err := s.History(ctx, prepared, 100)
			require.NoError(t, err)
			if tc.count > 20 {
				require.Equal(t, rows[:20], out.Items)
				require.Equal(t, rows[19].Ordinal, out.NextCursor)
			} else {
				require.Equal(t, rows, out.Items)
				require.Zero(t, out.NextCursor)
			}
			require.Equal(t, current, out.Current)
			if tc.snapshot {
				require.Equal(t, []string{"history", "current", "model"}, calls)
				require.Equal(t, prepared.Snapshot.CapturedAt, out.Snapshot.CapturedAt)
				require.Equal(t, prepared.Snapshot.Model, out.Snapshot.Model)
				require.Equal(t, tc.modelErr == nil, out.Snapshot.Available)
				if tc.modelErr != nil {
					require.Equal(t, tc.modelErr.Error(), out.Snapshot.Reason)
				} else {
					require.Empty(t, out.Snapshot.Reason)
				}
			} else {
				require.Equal(t, []string{"history", "current"}, calls)
				require.Nil(t, out.Snapshot)
			}
		})
	}
}

func TestHistoryReadErrorsStopAssembly(t *testing.T) {
	failure := errors.New("store failed")
	for _, stage := range []string{"history", "current"} {
		t.Run(stage, func(t *testing.T) {
			calls := 0
			store := mockdb.NewMockSideRequestStore(t)
			store.EXPECT().History(mock.Anything, mock.Anything, mock.Anything, mock.Anything).RunAndReturn(func(context.Context, string, int64, int) ([]dto.SideRequest, error) {
				if stage == "history" {
					return nil, failure
				}
				rows := make([]dto.SideRequest, 21)
				rows[19].Ordinal = 42
				return rows, nil
			}).Once()
			if stage == "current" {
				store.EXPECT().Current(mock.Anything, mock.Anything).RunAndReturn(func(context.Context, string) (*dto.SideRequest, error) {
					calls++
					return nil, failure
				}).Once()
			}
			s := &service{store: store}
			out, err := s.History(t.Context(), dto.SideRequestContext{Snapshot: &dto.SideQuestionSnapshot{}}, 0)
			require.ErrorIs(t, err, failure)
			require.Nil(t, out.Items)
			require.Nil(t, out.Current)
			require.Nil(t, out.Snapshot)
			if stage == "current" {
				require.Equal(t, 1, calls)
				require.EqualValues(t, 42, out.NextCursor)
			} else {
				require.Zero(t, calls)
				require.Zero(t, out.NextCursor)
			}
		})
	}
}

func TestHistoryWithoutDatabase(t *testing.T) {
	out, err := (&service{}).History(t.Context(), dto.SideRequestContext{}, 0)
	require.Equal(t, dto.SideRequestHistory{}, out)
	require.EqualError(t, err, "旁路服务不可用")
}
