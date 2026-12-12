package exploration

import (
	"errors"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/runtime"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	legacy "github.com/Autumn-27/artex/internal/compat/exploration"
	"github.com/stretchr/testify/require"
)

func TestNewMainSession(t *testing.T) {
	storeErr := errors.New("session insert failed")
	for _, tc := range []struct {
		name     string
		missing  bool
		deleting bool
		storeErr error
		kind     apperrors.Kind
		message  string
	}{
		{name: "success"},
		{name: "missing", missing: true, kind: apperrors.NotFound, message: "task not found"},
		{name: "deleting", deleting: true, kind: apperrors.Conflict, message: "任务正在删除，无法新建会话"},
		{name: "store failure", storeErr: storeErr, message: storeErr.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := mockdb.NewMockExplorationStore(t)
			if !tc.missing && !tc.deleting {
				store.EXPECT().NewMainSession().Return(db.MainSession{Seq: 3, CreatedAt: time.Date(2026, 12, 11, 9, 10, 11, 123456000, time.FixedZone("CST", 8*60*60))}, tc.storeErr).Once()
			}
			registry := mockruntime.NewMockTaskRegistry(t)
			registry.EXPECT().ResolveExplorationTask("active").Return(dto.ExplorationTask{ID: "7", ExplorationID: 42}, !tc.missing).Once()
			s := &service{
				registry: registry,
				runtime: legacy.Bindings{
					IsDeletingFunc: func(id string) bool {
						require.False(t, tc.missing)
						require.Equal(t, "7", id)
						return tc.deleting
					},
				},
				store: func(id int64) db.ExplorationStore {
					require.False(t, tc.missing || tc.deleting)
					require.EqualValues(t, 42, id)
					return store
				},
			}
			out, err := s.NewMainSession(t.Context(), "active")
			if tc.message == "" {
				require.NoError(t, err)
				require.Equal(t, dto.ExplorationNewMainSession{Seq: 3, CreatedAt: "2026-12-11T09:10:11+08:00", Current: 3}, out)
			} else {
				require.EqualError(t, err, tc.message)
				if tc.storeErr != nil {
					require.ErrorIs(t, err, tc.storeErr)
				} else {
					var app *apperrors.Error
					require.ErrorAs(t, err, &app)
					require.Equal(t, tc.kind, app.Kind)
				}
			}
		})
	}
}
