package siderequest

import (
	"context"
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/runtime"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	legacy "github.com/Autumn-27/artex/internal/compat/siderequest"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func readyRuntime() legacy.Bindings {
	return legacy.Bindings{ReadyFunc: func() bool { return true }}
}

func requirePrepareError(t *testing.T, err error, kind apperrors.Kind, message string) {
	t.Helper()
	require.EqualError(t, err, message)
	var appErr *apperrors.Error
	require.ErrorAs(t, err, &appErr)
	require.Equal(t, kind, appErr.Kind)
}

func TestPrepareChecksAvailabilityBeforeID(t *testing.T) {
	for _, s := range []*service{
		{},
		{store: mockdb.NewMockSideRequestStore(t), Runtime: legacy.Bindings{ReadyFunc: func() bool { return false }}},
	} {
		out, err := s.Prepare(t.Context(), dto.SideRequestParentRef{}, true)
		require.Equal(t, dto.SideRequestContext{}, out)
		requirePrepareError(t, err, apperrors.Unavailable, "旁路服务不可用")
	}
	s := &service{store: mockdb.NewMockSideRequestStore(t), Runtime: readyRuntime()}
	_, err := s.Prepare(t.Context(), dto.SideRequestParentRef{Kind: "conversation", ID: -1}, true)
	requirePrepareError(t, err, apperrors.Invalid, "bad id")
}

func TestPrepareConversationLookup(t *testing.T) {
	failure := errors.New("conversation read failed")
	for _, tc := range []struct {
		name string
		row  *db.Conversation
		err  error
	}{
		{name: "present", row: &db.Conversation{ID: 7}},
		{name: "missing"},
		{name: "read error", err: failure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conversations := mockdb.NewMockConversationStore(t)
			conversations.EXPECT().GetConversation(int64(7)).Return(tc.row, tc.err).Once()
			s := &service{store: mockdb.NewMockSideRequestStore(t), Runtime: readyRuntime(), conversations: conversations}
			out, err := s.Prepare(t.Context(), dto.SideRequestParentRef{Kind: "conversation", ID: 7}, false)
			switch {
			case tc.err != nil:
				require.ErrorIs(t, err, tc.err)
			case tc.row == nil:
				requirePrepareError(t, err, apperrors.NotFound, "conversation not found")
			default:
				require.NoError(t, err)
				require.Equal(t, dto.SideRequestContext{Parent: dto.SideQuestionParent{ConversationID: 7}}, out)
			}
		})
	}
}

func TestPrepareTaskAndWorkerValidation(t *testing.T) {
	failure := errors.New("read failed")
	for _, tc := range []struct {
		name        string
		key         string
		missing     bool
		taskMissing bool
		taskErr     error
		deleting    bool
		worker      bool
		intentID    int64
		node        *db.Node
		nodeErr     error
		kind        apperrors.Kind
		message     string
	}{
		{name: "exact raw task key", key: "007", missing: true, kind: apperrors.NotFound, message: "task not found"},
		{name: "missing persisted task", taskMissing: true, kind: apperrors.Conflict, message: "任务已归档或正在删除"},
		{name: "task read error", taskErr: failure},
		{name: "deleting before worker ID", deleting: true, worker: true, kind: apperrors.Conflict, message: "任务已归档或正在删除"},
		{name: "main task"},
		{name: "invalid intent ID", worker: true, kind: apperrors.Invalid, message: "bad intent id"},
		{name: "missing intent", worker: true, intentID: 9, kind: apperrors.NotFound, message: "intent not found"},
		{name: "wrong node kind", worker: true, intentID: 9, node: &db.Node{Kind: db.KindFact}, kind: apperrors.NotFound, message: "intent not found"},
		{name: "stopped worker", worker: true, intentID: 9, node: &db.Node{Kind: db.KindIntent, State: "stopped"}, kind: apperrors.Conflict, message: "Worker 已删除"},
		{name: "node read error", worker: true, intentID: 9, nodeErr: failure},
		{name: "paused worker", worker: true, intentID: 9, node: &db.Node{Kind: db.KindIntent, State: "paused"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key := tc.key
			if key == "" {
				key = "7"
			}
			registry := mockruntime.NewMockTaskRegistry(t)
			queries := mockruntime.NewMockTaskReader(t)
			tasks := mockdb.NewMockTaskStore(t)
			nodes := mockdb.NewMockExplorationStore(t)
			registry.EXPECT().ExplorationID(key).Return(int64(70), !tc.missing).Once()
			if !tc.missing {
				var row *db.Task
				if !tc.taskMissing {
					row = &db.Task{ID: 7}
				}
				tasks.EXPECT().GetTask(int64(7)).Return(row, tc.taskErr).Once()
				if !tc.taskMissing && tc.taskErr == nil {
					queries.EXPECT().IsDeleting(key).Return(tc.deleting).Once()
					if !tc.deleting && tc.worker && tc.intentID > 0 {
						nodes.EXPECT().GetNode(tc.intentID).Return(tc.node, tc.nodeErr).Once()
					}
				}
			}
			s := &service{
				store: mockdb.NewMockSideRequestStore(t), Runtime: readyRuntime(), registry: registry, queries: queries, tasks: tasks,
				explorations: func(id int64) db.ExplorationStore { require.EqualValues(t, 70, id); return nodes },
			}
			kind := "main"
			if tc.worker {
				kind = "worker"
			}
			out, err := s.Prepare(t.Context(), dto.SideRequestParentRef{Kind: kind, ID: 7, TaskKey: key, IntentID: tc.intentID}, false)
			switch {
			case tc.taskErr != nil || tc.nodeErr != nil:
				require.ErrorIs(t, err, failure)
			case tc.message != "":
				requirePrepareError(t, err, tc.kind, tc.message)
			default:
				require.NoError(t, err)
				require.Equal(t, dto.SideQuestionParent{TaskID: 7, ExplorationID: 70, IntentID: tc.intentID}, out.Parent)
				require.Nil(t, out.Snapshot)
			}
		})
	}
}

func TestPrepareSnapshotPrefersMemoryAndPreservesContext(t *testing.T) {
	parent := dto.SideQuestionParent{ConversationID: 7}
	for _, tc := range []struct {
		name         string
		withSnapshot bool
		cached       bool
		missing      bool
		err          error
	}{
		{name: "delete skips snapshots"},
		{name: "latest memory snapshot", withSnapshot: true, cached: true},
		{name: "persisted fallback", withSnapshot: true},
		{name: "no snapshot", withSnapshot: true, missing: true},
		{name: "read error", withSnapshot: true, err: errors.New("snapshot read failed")},
		{name: "cancelled request", withSnapshot: true, err: context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if errors.Is(tc.err, context.Canceled) {
				cancel()
			}
			conversations := mockdb.NewMockConversationStore(t)
			conversations.EXPECT().GetConversation(int64(7)).Return(&db.Conversation{ID: 7}, nil).Once()
			snap := &dto.SideQuestionSnapshot{Parent: parent, RunID: 2, Version: 3}
			var calls []string
			runtime := readyRuntime()
			runtime.LatestSnapshotFunc = func(p dto.SideQuestionParent) *dto.SideQuestionSnapshot {
				calls = append(calls, "memory")
				require.Equal(t, parent, p)
				if tc.cached {
					return snap
				}
				return nil
			}
			store := mockdb.NewMockSideRequestStore(t)
			if tc.withSnapshot && !tc.cached {
				store.EXPECT().Snapshot(mock.Anything, mock.Anything).RunAndReturn(func(gotCtx context.Context, key string) (*dto.SideQuestionSnapshot, error) {
					calls = append(calls, "database")
					require.Same(t, ctx, gotCtx)
					require.Equal(t, parent.Key(), key)
					if tc.err != nil || tc.missing {
						return nil, tc.err
					}
					return snap, nil
				}).Once()
			}
			s := &service{
				Runtime: runtime, conversations: conversations,
				store: store,
			}
			out, err := s.Prepare(ctx, dto.SideRequestParentRef{Kind: "conversation", ID: 7}, tc.withSnapshot)
			require.ErrorIs(t, err, tc.err)
			require.Equal(t, parent, out.Parent)
			switch {
			case !tc.withSnapshot:
				require.Empty(t, calls)
			case tc.cached:
				require.Equal(t, []string{"memory"}, calls)
			default:
				require.Equal(t, []string{"memory", "database"}, calls)
			}
			if tc.withSnapshot && !tc.missing && tc.err == nil {
				require.Same(t, snap, out.Snapshot)
			} else {
				require.Nil(t, out.Snapshot)
			}
		})
	}
}
