package siderequest

import (
	"context"
	"errors"
	"strings"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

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
			runs := mockruntime.NewMockSideRuntime(t)
			s := &service{runs: runs}
			if tc.stopping {
				runs.EXPECT().Reserve().Return(nil, apperrors.New(apperrors.Unavailable, "server is stopping")).Once()
			} else {
				res := mockruntime.NewMockSideAdmission(t)
				runs.EXPECT().Reserve().Return(res, nil).Once()
				res.EXPECT().Abort().Once()
			}
			registry := mockruntime.NewMockTaskRegistry(t)
			s.registry = registry
			if !tc.invalid && !tc.stopping {
				registry.EXPECT().IsDeleting("42").Return(tc.deleting).Once()
			}
			parent := dto.SideQuestionParent{TaskID: 42, ExplorationID: 8}
			store := mockdb.NewMockSideRequestStore(t)
			if !tc.stopping && !tc.deleting && !tc.invalid {
				store.EXPECT().Existing(t.Context(), parent.Key(), tc.clientID).Return(tc.existing, tc.storeErr).Once()
			}

			s.store = store
			out, err := s.Submit(t.Context(), dto.SideRequestContext{Parent: parent}, dto.SideRequestInput{Question: tc.question, ClientID: tc.clientID}, nil)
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
		})
	}
}

func TestSubmitPreparesBeforeMentionsAndHandsOffValues(t *testing.T) {
	for _, stage := range []string{"prepare", "mentions", "begin", "accepted"} {
		t.Run(stage, func(t *testing.T) {
			ctx := t.Context()
			parent := dto.SideQuestionParent{ConversationID: 7}
			snap := dto.SideQuestionSnapshot{Parent: parent, RunID: 3, Version: 2}
			in := dto.SideRequestInput{Question: "question", ClientID: "id"}
			row := &dto.SideRequest{ID: "stored", Question: in.Question}
			store := mockdb.NewMockSideRequestStore(t)
			runs := mockruntime.NewMockSideRuntime(t)
			res := mockruntime.NewMockSideAdmission(t)
			s := &service{store: store, runs: runs}
			failure := errors.New("failed")
			errAt := func(step string) error {
				if step == stage {
					return failure
				}
				return nil
			}
			calls := []*mock.Call{
				runs.EXPECT().Reserve().Return(res, nil).Once(),
				store.EXPECT().Existing(ctx, parent.Key(), "id").Return(nil, nil).Once(),
				res.EXPECT().Prepare(snap).Return(errAt("prepare")).Once(),
			}
			if stage == "begin" || stage == "accepted" {
				calls = append(calls, res.EXPECT().Begin(ctx, in, "expanded").Return(row, errAt("begin")).Once())
			}
			mock.InOrder(append(calls, res.EXPECT().Abort().Once())...)
			expanded := false
			out, err := s.Submit(ctx, dto.SideRequestContext{Parent: parent, Snapshot: &snap}, dto.SideRequestInput{Question: " question \n", ClientID: "id"}, func(question string) (string, error) {
				require.Equal(t, in.Question, question)
				require.False(t, expanded)
				res.AssertNumberOfCalls(t, "Prepare", 1)
				res.AssertNumberOfCalls(t, "Begin", 0)
				expanded = true
				return "expanded", errAt("mentions")
			})
			require.Equal(t, stage != "prepare", expanded)
			if stage == "accepted" {
				require.NoError(t, err)
				require.Equal(t, dto.SideRequestSubmission{Request: row}, out)
			} else {
				require.ErrorIs(t, err, failure)
				require.Zero(t, out)
			}
		})
	}
}

func TestCancelReadsPersistedRequestAndClearDelegates(t *testing.T) {
	store := mockdb.NewMockSideRequestStore(t)
	runs := mockruntime.NewMockSideRuntime(t)
	s := &service{store: store, runs: runs}
	ctx := t.Context()
	failure := errors.New("database unavailable")
	store.EXPECT().Request(ctx, "error").Return(nil, failure).Once()
	store.EXPECT().Request(ctx, "missing").Return(nil, nil).Once()
	store.EXPECT().Request(ctx, "active").Return(&dto.SideRequest{ID: "active"}, nil).Twice()
	runs.EXPECT().Cancel("active").Twice()
	parent := dto.SideQuestionParent{ConversationID: 1}
	runs.EXPECT().Clear(ctx, parent).Return(failure).Once()
	require.ErrorIs(t, s.Cancel(ctx, "error"), failure)
	requirePrepareError(t, s.Cancel(ctx, "missing"), apperrors.NotFound, "side question not found")
	require.NoError(t, s.Cancel(ctx, "active"))
	require.NoError(t, s.Cancel(ctx, "active"))
	require.ErrorIs(t, s.Clear(ctx, parent), failure)
}
