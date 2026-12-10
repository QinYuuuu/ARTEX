package logs

import (
	"context"
	"errors"
	"testing"
	"time"

	dbmocks "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	runtimemocks "github.com/Autumn-27/artex/_mocks/logruntime"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestHistoryContracts(t *testing.T) {
	for _, tc := range []struct {
		name        string
		before      int64
		limit, want int
	}{
		{"latest", 0, 2, 2}, {"negative cursor", -1, 2, 2}, {"older", 99, 2, 2}, {"clamp", 99, 900, 500}, {"zero", 0, 0, 0}, {"negative limit", 99, -1, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := dbmocks.NewMockLogStore(t)
			s := &service{store: store}
			var rows []*db.DBLog
			var storageErr error
			if tc.want < 0 {
				storageErr = errors.New("LIMIT must not be negative")
			} else if tc.want > 0 {
				rows = []*db.DBLog{{ID: 7, Text: "line", CreatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}}
			}
			if tc.before <= 0 {
				store.EXPECT().Recent(mock.Anything, tc.want).Return(rows, storageErr).Once()
			} else {
				store.EXPECT().Before(mock.Anything, tc.before, tc.want).Return(rows, storageErr).Once()
			}
			out, err := s.History(t.Context(), tc.before, tc.limit)
			if storageErr != nil {
				require.EqualError(t, err, "db: "+storageErr.Error())
				return
			}
			require.NoError(t, err)
			require.NotNil(t, out.Items)
			require.Equal(t, len(rows) == tc.want, out.HasMore)
			if len(out.Items) > 0 {
				require.Zero(t, out.Items[0].Seq)
				require.Equal(t, int64(7), out.Items[0].DBID)
				require.Equal(t, "2026-01-02T03:04:05Z", out.Items[0].TS)
			}
		})
	}
	out, err := (&service{}).History(t.Context(), 1, 0)
	require.NoError(t, err)
	require.Empty(t, out.Items)
	require.NotNil(t, out.Items)
	require.False(t, out.HasMore)
}

func TestRuntimeValues(t *testing.T) {
	runtime := runtimemocks.NewMockReader(t)
	s := &service{runtime: runtime}
	page := dto.LogPage{Cursor: 9}
	runtime.EXPECT().Recent(int64(8), 500).Return(page).Once()
	require.Equal(t, page, s.Recent(t.Context(), 8, 500))
	stream := dto.LogStream{ID: 3, Cursor: 9}
	runtime.EXPECT().Open(int64(8)).Return(stream).Once()
	require.Equal(t, stream, s.OpenStream(t.Context(), 8))
	runtime.EXPECT().Next(mock.Anything, uint64(3)).Return(dto.LogLine{}, context.Canceled).Once()
	_, err := s.Next(t.Context(), 3)
	require.ErrorIs(t, err, context.Canceled)
	runtime.EXPECT().Close(uint64(3)).Once()
	s.CloseStream(3)
}

func TestConstructionBorrowsSharedRuntime(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	release, err := legacydb.Register(cfg, nil)
	require.NoError(t, err)
	defer release()
	first, err := New(cfg)
	require.NoError(t, err)
	second, err := New(cfg)
	require.NoError(t, err)
	require.Same(t, first.(*service).runtime, second.(*service).runtime)
	stream := first.OpenStream(t.Context(), 0)
	second.CloseStream(stream.ID)
	_, err = New(&config.Config{RuntimeID: "missing"})
	require.Error(t, err)
}
