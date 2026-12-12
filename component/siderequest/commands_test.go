package siderequest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/runtime"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	legacy "github.com/Autumn-27/artex/internal/compat/siderequest"
	"github.com/Autumn-27/artex/internal/lifecycle"
	sideruntime "github.com/Autumn-27/artex/internal/runtime/siderequest"
	"github.com/Autumn-27/norma/llm"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func commandService(t *testing.T) (*service, *lifecycle.Group) {
	t.Helper()
	users := &lifecycle.Group{}
	s := &service{runs: sideruntime.New(t.Context(), users)}
	t.Cleanup(func() { users.Cancel(nil); users.Wait() })
	return s, users
}

func TestSubmitValidationAndIdempotency(t *testing.T) {
	for _, tc := range []struct {
		name, question, clientID    string
		stopping, deleting, invalid bool
		existing                    *dto.SideRequest
		storeErr                    error
		kind                        apperrors.Kind
		message                     string
	}{
		{name: "shutdown precedes validation", stopping: true, kind: apperrors.Unavailable, message: "server is stopping"},
		{name: "blank", invalid: true, question: " \n ", clientID: "id", kind: apperrors.Invalid},
		{name: "too long", invalid: true, question: strings.Repeat("问", 4001), clientID: "id", kind: apperrors.Invalid},
		{name: "bad ID", invalid: true, question: "question", clientID: "bad/id", kind: apperrors.Invalid},
		{name: "deletion precedes reuse", question: "question", clientID: "id", deleting: true, kind: apperrors.Conflict, message: "任务正在归档或删除"},
		{name: "lookup error", question: "question", clientID: "id", storeErr: context.Canceled},
		{name: "reused without snapshot", question: " question \n", clientID: "id", existing: &dto.SideRequest{ID: "stored", Question: "question"}},
		{name: "changed question", question: "other", clientID: "id", existing: &dto.SideRequest{Question: "question"}, kind: apperrors.Conflict, message: "同一请求 ID 不能用于不同问题"},
		{name: "missing snapshot", question: "question", clientID: "id", kind: apperrors.Conflict, message: "尚无上下文快照，请先运行主 Agent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, users := commandService(t)
			if tc.stopping {
				users.Seal()
			}
			queries := mockruntime.NewMockTaskReader(t)
			s.queries = queries
			if !tc.invalid && !tc.stopping {
				queries.EXPECT().IsDeleting("42").Return(tc.deleting).Once()
			}
			parent := dto.SideQuestionParent{TaskID: 42, ExplorationID: 8}
			store := mockdb.NewMockSideRequestStore(t)
			if !tc.stopping && !tc.deleting && !tc.invalid {
				store.EXPECT().Existing(t.Context(), parent.Key(), tc.clientID).Return(tc.existing, tc.storeErr).Once()
			}

			s.store = store
			out, err := s.Submit(t.Context(), dto.SideRequestContext{Parent: parent}, dto.SideRequestInput{Question: tc.question, ClientID: tc.clientID})
			if tc.message != "" || tc.invalid {
				message := tc.message
				if tc.invalid {
					message = "问题须为 1–4000 字符，并提供有效请求 ID"
				}
				requirePrepareError(t, err, tc.kind, message)
			} else if tc.storeErr != nil {
				require.ErrorIs(t, err, tc.storeErr)
			} else {
				require.NoError(t, err)
				require.Equal(t, dto.SideRequestSubmission{Request: tc.existing, Reused: true}, out)
			}
			// Every non-launch path must release its lifecycle reservation.
			users.Wait()
		})
	}
}

func TestSubmitWriteOrderAndFailures(t *testing.T) {
	for _, stage := range []string{"provider", "mentions", "snapshot", "start", "not created", "created"} {
		t.Run(stage, func(t *testing.T) {
			s, users := commandService(t)
			submitCtx, cancelSubmit := context.WithCancel(t.Context())
			defer cancelSubmit()
			submitted := make(chan struct{})
			failure := errors.New(stage + " failed")
			var calls []string
			step := func(name string) error {
				calls = append(calls, name)
				if name == stage {
					return failure
				}
				return nil
			}
			parent := dto.SideQuestionParent{ConversationID: 7}
			snapshot := dto.SideQuestionSnapshot{Parent: parent, RunID: 8}
			row := &dto.SideRequest{ID: "stored", Question: "question"}
			store := mockdb.NewMockSideRequestStore(t)
			store.EXPECT().Existing(mock.Anything, mock.Anything, mock.Anything).RunAndReturn(func(context.Context, string, string) (*dto.SideRequest, error) { return nil, step("existing") }).Once()
			if stage != "provider" && stage != "mentions" {
				store.EXPECT().SaveSnapshot(mock.Anything, mock.Anything).RunAndReturn(func(ctx context.Context, got dto.SideQuestionSnapshot) error {
					require.Same(t, submitCtx, ctx)
					require.Equal(t, snapshot, got)
					return step("snapshot")
				}).Once()
			}
			if stage == "start" || stage == "not created" || stage == "created" {
				store.EXPECT().Start(mock.Anything, mock.Anything, mock.Anything, mock.Anything).RunAndReturn(func(ctx context.Context, got dto.SideQuestionSnapshot, id, question string) (*dto.SideRequest, bool, error) {
					require.Same(t, submitCtx, ctx)
					require.Equal(t, snapshot, got)
					require.Equal(t, "id", id)
					require.Equal(t, "question", question)
					return row, stage != "not created", step("start")
				}).Once()
			}

			s.store = store
			mentions := mockcomponent.NewMockChatMentions(t)
			s.mentions = mentions
			if stage != "provider" {
				mentions.EXPECT().Compose(submitCtx, "question").RunAndReturn(func(context.Context, string) (string, error) { return "expanded question", step("mentions") }).Once()
			}
			type execution struct {
				question string
				snapshot dto.SideQuestionSnapshot
				parent   dto.SideQuestionParent
				id       string
				timeout  time.Duration
				err      error
			}
			started := make(chan execution, 1)
			s.Runtime = legacy.Bindings{
				ProviderFunc: func(dto.SideQuestionModel) (llm.Provider, error) { return nil, step("provider") },
				RunFunc: func(ctx context.Context, cancel context.CancelFunc, row dto.SideRequest, p dto.SideQuestionParent, _ llm.Provider, snap dto.SideQuestionSnapshot, q string) {
					<-submitted
					deadline, _ := ctx.Deadline()
					started <- execution{q, snap, p, row.ID, time.Until(deadline), ctx.Err()}
				},
			}
			out, err := s.Submit(submitCtx, dto.SideRequestContext{Parent: parent, Snapshot: &snapshot}, dto.SideRequestInput{Question: " question ", ClientID: "id"})
			cancelSubmit()
			close(submitted)
			if stage == "created" || stage == "not created" {
				require.NoError(t, err)
				require.Equal(t, dto.SideRequestSubmission{Request: row}, out)
			} else if stage == "provider" || stage == "start" {
				requirePrepareError(t, err, apperrors.Conflict, failure.Error())
			} else {
				require.ErrorIs(t, err, failure)
			}
			users.Wait()
			expected := []string{"existing", "provider", "mentions", "snapshot", "start"}
			for i, name := range expected {
				if name == stage {
					expected = expected[:i+1]
					break
				}
			}
			require.Equal(t, expected, calls)
			if stage == "created" {
				got := <-started
				require.NoError(t, got.err, "request cancellation must not cancel accepted background work")
				require.Equal(t, "expanded question", got.question)
				require.Equal(t, snapshot, got.snapshot)
				require.Equal(t, parent, got.parent)
				require.Equal(t, row.ID, got.id)
				require.InDelta(t, 120, got.timeout.Seconds(), 2)
			} else {
				require.Empty(t, started)
			}
			count, _ := s.runs.Occupancy(parent.Key())
			require.Zero(t, count)
		})
	}
}

func TestConcurrentSubmitSharesAdmissionAndLimits(t *testing.T) {
	s, users := commandService(t)
	mentions := mockcomponent.NewMockChatMentions(t)
	mentions.EXPECT().Compose(mock.Anything, "question").Return("question", nil).Times(4)
	s.mentions = mentions
	s.Runtime = legacy.Bindings{
		ProviderFunc: func(dto.SideQuestionModel) (llm.Provider, error) { return nil, nil },
		RunFunc: func(ctx context.Context, _ context.CancelFunc, _ dto.SideRequest, _ dto.SideQuestionParent, _ llm.Provider, _ dto.SideQuestionSnapshot, _ string) {
			<-ctx.Done()
		},
	}
	store := mockdb.NewMockSideRequestStore(t)
	store.EXPECT().Existing(mock.Anything, mock.Anything, mock.Anything).RunAndReturn(func(context.Context, string, string) (*dto.SideRequest, error) { return nil, nil }).Times(13)
	store.EXPECT().SaveSnapshot(mock.Anything, mock.Anything).RunAndReturn(func(context.Context, dto.SideQuestionSnapshot) error { return nil }).Times(4)
	store.EXPECT().Start(mock.Anything, mock.Anything, mock.Anything, mock.Anything).RunAndReturn(func(_ context.Context, snap dto.SideQuestionSnapshot, id, question string) (*dto.SideRequest, bool, error) {
		return &dto.SideRequest{ID: snap.Parent.Key(), Question: question}, true, nil
	}).Times(4)

	s.store = store
	second := *s // Independently constructed components borrow the same state.
	submit := func(service *service, id int64) error {
		p := dto.SideQuestionParent{ConversationID: id}
		_, err := service.Submit(t.Context(), dto.SideRequestContext{Parent: p, Snapshot: &dto.SideQuestionSnapshot{Parent: p}}, dto.SideRequestInput{Question: "question", ClientID: "id"})
		return err
	}
	var wg sync.WaitGroup
	results := make(chan error, 8)
	for i := range 8 {
		wg.Go(func() {
			if i%2 == 0 {
				results <- submit(s, 1)
			} else {
				results <- submit(&second, 1)
			}
		})
	}
	wg.Wait()
	close(results)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
		} else {
			requirePrepareError(t, err, apperrors.Conflict, db.ErrSideBusy.Error())
		}
	}
	require.Equal(t, 1, successes)
	for id := int64(2); id <= 4; id++ {
		require.NoError(t, submit(&second, id))
	}
	requirePrepareError(t, submit(s, 1), apperrors.Conflict, db.ErrSideBusy.Error())
	requirePrepareError(t, submit(s, 5), apperrors.RateLimited, "旁路请求已达并发上限，请稍后重试")
	users.Cancel(nil)
	users.Wait()
}

func TestCancelReadsPersistedRequestAndClearCancelsOnlyParent(t *testing.T) {
	s, _ := commandService(t)
	contexts := map[string]context.Context{}
	release := make(chan struct{})
	defer close(release)
	for id := int64(1); id <= 2; id++ {
		parent, finish, ok := s.runs.Begin()
		require.True(t, ok)
		started := make(chan context.Context, 1)
		unlock := s.runs.LockCommands()
		s.runs.Start(parent, time.Minute, fmt.Sprint(id), dto.SideQuestionParent{ConversationID: id}, finish, func(ctx context.Context, _ context.CancelFunc) { started <- ctx; <-release })
		unlock()
		contexts[fmt.Sprint(id)] = <-started
	}
	failure := errors.New("database unavailable")
	store := mockdb.NewMockSideRequestStore(t)
	store.EXPECT().Request(mock.Anything, mock.Anything).RunAndReturn(func(ctx context.Context, id string) (*dto.SideRequest, error) {
		require.Same(t, t.Context(), ctx)
		switch id {
		case "error":
			return nil, failure
		case "missing":
			return nil, nil
		default:
			return &dto.SideRequest{ID: id}, nil
		}
	}).Times(5)
	store.EXPECT().Clear(mock.Anything, mock.Anything).RunAndReturn(func(ctx context.Context, key string) error {
		require.Same(t, t.Context(), ctx)
		require.Equal(t, "conv-1", key)
		require.ErrorIs(t, contexts["1"].Err(), context.Canceled, "cancel before clearing persisted history")
		require.NoError(t, contexts["2"].Err())
		return failure
	}).Once()
	s.store = store
	require.ErrorIs(t, s.Cancel(t.Context(), "error"), failure)
	requirePrepareError(t, s.Cancel(t.Context(), "missing"), apperrors.NotFound, "side question not found")
	require.NoError(t, s.Cancel(t.Context(), "completed"))
	require.ErrorIs(t, s.Clear(t.Context(), dto.SideQuestionParent{ConversationID: 1}), failure)
	require.NoError(t, s.Cancel(t.Context(), "2"))
	require.NoError(t, s.Cancel(t.Context(), "2"))
	require.ErrorIs(t, contexts["2"].Err(), context.Canceled)
}
