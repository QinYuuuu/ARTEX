package siderequest

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockmodel "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime/sidemodel"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/lifecycle"
	"github.com/Autumn-27/norma/llm"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func startAnswer(t *testing.T, users lifecycle.Group, store *mockdb.MockSideRequestStore, e dto.SideRequest, snap dto.SideQuestionSnapshot, provider llm.Provider) *State {
	t.Helper()
	models := mockmodel.NewMockModels(t)
	cfg := dto.ModelConfig{Model: "fixture"}
	snap.Model = ModelForConfig(cfg, 0, "fixture")
	models.EXPECT().DirectProvider().Return(provider, cfg, true).Once()
	state := New(t.Context(), users, models, 1024)
	state.store = store
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	mock.InOrder(
		store.EXPECT().SaveSnapshot(ctx, snap).Return(nil).Once(),
		store.EXPECT().Start(ctx, snap, "id", "question").Return(&e, true, nil).Once(),
	)
	res, err := state.Reserve()
	require.NoError(t, err)
	defer res.Abort()
	require.NoError(t, res.Prepare(snap))
	got, err := res.Begin(ctx, dto.SideRequestInput{ClientID: "id", Question: "question"}, "expanded question")
	require.NoError(t, err)
	require.Equal(t, e, *got)
	return state
}

func TestAcceptedRunSurvivesRequestAndKeepsSlotThroughFinalWrite(t *testing.T) {
	_, store, e, snap := executionFixture(t)
	users := lifecycle.New()
	started := make(chan context.Context, 1)
	messages := make(chan []llm.Message, 1)
	writing := make(chan dto.SideRequest, 1)
	unblock := make(chan struct{})
	release := sync.OnceFunc(func() { close(unblock) })
	defer func() { release(); users.Cancel(nil); users.Wait() }()
	store.EXPECT().Memory(mock.Anything, e).Return(dto.SideQuestionMemory{}, nil).Once()
	store.EXPECT().ReplayPage(mock.Anything, admittedRequest(e), int64(0)).Return(nil, nil).Once()
	store.EXPECT().Update(mock.Anything, mock.Anything).RunAndReturn(func(ctx context.Context, row dto.SideRequest) (bool, error) {
		if !row.Running() {
			writing <- row
			<-unblock
		}
		return true, nil
	})
	provider := &tests.LLMProvider{CompleteFunc: func(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
		messages <- req.Messages
		started <- ctx
		<-ctx.Done()
		return llm.Message{}, "", llm.Usage{}, ctx.Err()
	}}
	state := startAnswer(t, users, store, e, snap, provider)
	var ctx context.Context
	select {
	case ctx = <-started:
	case <-time.After(time.Second):
		t.Fatal("answer did not start")
	}
	require.NoError(t, ctx.Err())
	sent := <-messages
	require.Contains(t, sent[len(sent)-1].Text(), "expanded question")
	deadline, ok := ctx.Deadline()
	require.True(t, ok)
	require.InDelta(t, 120, time.Until(deadline).Seconds(), 2)
	state.Cancel(e.ID)
	state.Cancel(e.ID)
	select {
	case row := <-writing:
		require.Equal(t, "cancelled", row.Status)
	case <-time.After(time.Second):
		t.Fatal("no final write")
	}
	users.Cancel(nil)
	count, busy := state.occupancy(snap.Parent.Key())
	require.Equal(t, 1, count)
	require.True(t, busy)
	stopped := make(chan struct{})
	go func() { users.Wait(); close(stopped) }()
	select {
	case <-stopped:
		t.Fatal("released before final write")
	default:
	}
	release()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("shutdown did not finish")
	}
	count, busy = state.occupancy(snap.Parent.Key())
	require.Zero(t, count)
	require.False(t, busy)
	_, err := state.Reserve()
	require.EqualError(t, err, "server is stopping")
}

func TestBeginFailureAndReuseReleaseReservation(t *testing.T) {
	for _, stage := range []string{"snapshot", "start", "not created"} {
		t.Run(stage, func(t *testing.T) {
			_, store, e, snap := executionFixture(t)
			users := lifecycle.New()
			models := mockmodel.NewMockModels(t)
			cfg := dto.ModelConfig{Model: "fixture"}
			snap.Model = ModelForConfig(cfg, 0, "fixture")
			models.EXPECT().DirectProvider().Return(&tests.LLMProvider{}, cfg, true).Once()
			state := New(t.Context(), users, models, 1024)
			state.store = store
			failure := errors.New("write failed")
			if stage == "snapshot" {
				store.EXPECT().SaveSnapshot(t.Context(), snap).Return(failure).Once()
			} else {
				var err error
				if stage == "start" {
					err = failure
				}
				mock.InOrder(store.EXPECT().SaveSnapshot(t.Context(), snap).Return(nil).Once(),
					store.EXPECT().Start(t.Context(), snap, "id", "question").Return(&e, false, err).Once())
			}
			res, err := state.Reserve()
			require.NoError(t, err)
			require.NoError(t, res.Prepare(snap))
			row, err := res.Begin(t.Context(), dto.SideRequestInput{ClientID: "id", Question: "question"}, "expanded")
			switch stage {
			case "snapshot":
				require.ErrorIs(t, err, failure)
			case "start":
				require.Equal(t, apperrors.New(apperrors.Conflict, failure.Error()), err)
			default:
				require.NoError(t, err)
				require.Equal(t, &e, row)
			}
			require.Empty(t, state.runs)
			require.Empty(t, state.commands)
			users.Wait()
		})
	}
}

func TestConcurrentAdmissionAndLimits(t *testing.T) {
	users := lifecycle.New()
	models := mockmodel.NewMockModels(t)
	cfg := dto.ModelConfig{Model: "fixture"}
	models.EXPECT().DirectProvider().Return(&tests.LLMProvider{}, cfg, true)
	state := New(t.Context(), users, models, 1024)
	store := mockdb.NewMockSideRequestStore(t)
	state.store = store
	defer func() { users.Cancel(nil); users.Wait() }()
	store.EXPECT().SaveSnapshot(mock.Anything, mock.Anything).Return(nil).Times(4)
	store.EXPECT().Start(mock.Anything, mock.Anything, mock.Anything, mock.Anything).RunAndReturn(func(_ context.Context, snap dto.SideQuestionSnapshot, id, question string) (*dto.SideRequest, bool, error) {
		return &dto.SideRequest{ID: snap.Parent.Key(), Question: question, Status: "running"}, true, nil
	}).Times(4)
	store.EXPECT().Memory(mock.Anything, mock.Anything).RunAndReturn(func(ctx context.Context, _ dto.SideRequest) (dto.SideQuestionMemory, error) {
		<-ctx.Done()
		return dto.SideQuestionMemory{}, ctx.Err()
	}).Times(4)
	store.EXPECT().Update(mock.Anything, mock.Anything).Return(true, nil).Times(4)
	submit := func(id int64) error {
		res, err := state.Reserve()
		if err != nil {
			return err
		}
		defer res.Abort()
		snap := dto.SideQuestionSnapshot{Parent: dto.SideQuestionParent{ConversationID: id}, Model: ModelForConfig(cfg, 0, "fixture")}
		if err := res.Prepare(snap); err != nil {
			return err
		}
		_, err = res.Begin(t.Context(), dto.SideRequestInput{ClientID: "id", Question: "question"}, "expanded")
		return err
	}
	var wg sync.WaitGroup
	results := make(chan error, 8)
	for range 8 {
		wg.Go(func() { results <- submit(1) })
	}
	wg.Wait()
	close(results)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
		} else {
			require.Equal(t, apperrors.New(apperrors.Conflict, db.ErrSideBusy.Error()), err)
		}
	}
	require.Equal(t, 1, successes)
	for id := int64(2); id <= 4; id++ {
		require.NoError(t, submit(id))
	}
	require.Equal(t, apperrors.New(apperrors.Conflict, db.ErrSideBusy.Error()), submit(1))
	require.Equal(t, apperrors.New(apperrors.RateLimited, "旁路请求已达并发上限，请稍后重试"), submit(5))
}
