package exploration

import (
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

func TestAppendRetriesSameEventUntilCommitted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		events := mockdb.NewMockExplorationActivityStore(t)
		w := Publisher{Activities: events, Explorations: mockdb.NewMockExplorationStore(t)}
		info := dto.TaskInfo{ID: "7", ExplorationID: 70}
		node, tokens, seg := int64(10), 15, 0
		event := dto.ActivityEvent{NodeID: &node, Worker: "planner", Kind: "result", Detail: "detail", MainSeg: &seg, OutputTokens: &tokens}
		events.EXPECT().AppendActivity(info.ExplorationID, db.Activity(event)).Return(0, errors.New("retry")).Twice()
		events.EXPECT().AppendActivity(info.ExplorationID, db.Activity(event)).Return(42, nil).Once()
		start := time.Now()
		id, err := w.appendActivity(info, event)
		require.NoError(t, err)
		require.EqualValues(t, 42, id)
		require.Equal(t, 75*time.Millisecond, time.Since(start))
	})
}

func TestAppendDiagnosesOnlyFinalParentViolation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cause error
		probe bool
		want  string
	}{
		{"foreign key", fmt.Errorf("append: %w", &pgconn.PgError{Code: "23503"}), true, "FK诊断: task.ExplorationID=70 exploration存在=false 引用它的task数=0 MAX(exploration.id)=71"},
		{"unique", &pgconn.PgError{Code: "23505"}, false, "unique_violation(23505)"},
		{"other postgres", &pgconn.PgError{Code: "22021"}, false, "pg_error(22021)"},
		{"other", errors.New("failed"), false, "write_error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				events := mockdb.NewMockExplorationActivityStore(t)
				explorations := mockdb.NewMockExplorationStore(t)
				w := Publisher{Activities: events, Explorations: explorations}
				info := dto.TaskInfo{ID: "7", ExplorationID: 70}
				event := dto.ActivityEvent{Kind: "text", Summary: "a\nb"}
				appendCall := events.EXPECT().AppendActivity(info.ExplorationID, db.Activity(event)).Return(0, tc.cause).Times(3)
				if tc.probe {
					explorations.EXPECT().ExplorationDiag(info.ExplorationID).Return(false, 0, 71, nil).Once().NotBefore(appendCall)
				}
				id, err := w.appendActivity(info, event)
				require.Zero(t, id)
				require.ErrorIs(t, err, tc.cause)
				require.ErrorContains(t, err, tc.want)
				require.ErrorContains(t, err, `summary="a b"`)
			})
		})
	}
}
