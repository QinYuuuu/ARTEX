package siderequest

import (
	"context"
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/internal/lifecycle"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	sideruntime "github.com/Autumn-27/artex/internal/runtime/siderequest"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/stretchr/testify/require"
)

func TestNewRequiresInitializedRuntime(t *testing.T) {
	for _, cfg := range []*config.Config{nil, {}, {RuntimeID: "uninitialized-constructor-test"}} {
		requests, err := New(cfg)
		require.Nil(t, requests)
		require.Error(t, err)
	}
}

func TestNewBorrowsExistingTaskRegistryAndSnapshotState(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	runs := sideruntime.New(t.Context(), &lifecycle.Group{})
	snapshot := &dto.SideQuestionSnapshot{RunID: 1}
	runs.PublishSnapshot(*snapshot)
	release, err := sideruntime.Bind(cfg, t.Context(), runs)
	require.NoError(t, err)
	t.Cleanup(release)
	_, err = New(cfg)
	require.ErrorContains(t, err, "task runtime is not initialized")
	registry := taskruntime.NewRegistry()
	releaseTasks, err := taskruntime.Bind(cfg, registry, nil)
	require.NoError(t, err)
	t.Cleanup(releaseTasks)
	models := &llmruntime.Runtime{}
	models.Initialize()
	releaseModels, err := llmruntime.Bind(cfg, models)
	require.NoError(t, err)
	t.Cleanup(releaseModels)
	first, err := New(cfg)
	require.NoError(t, err)
	second, err := New(cfg)
	require.NoError(t, err)
	for _, component := range []*service{first.(*service), second.(*service)} {
		require.Same(t, registry, component.registry)
		require.Same(t, runs, component.runs)
		require.Equal(t, snapshot, component.runs.LatestSnapshot(dto.SideQuestionParent{}))
	}
	snapshot = &dto.SideQuestionSnapshot{RunID: 2}
	runs.PublishSnapshot(*snapshot)
	for _, component := range []*service{first.(*service), second.(*service)} {
		require.Equal(t, snapshot, component.runs.LatestSnapshot(dto.SideQuestionParent{}))
	}
}

func TestRequestUsesStoreWithoutLegacyRuntime(t *testing.T) {
	stored := &dto.SideRequest{ID: "request-id", Answer: "partial answer", Status: "running", Sequence: 3}
	storeErr := errors.New("read failed")
	for _, tc := range []struct {
		name    string
		request *dto.SideRequest
		err     error
	}{
		{name: "stored request", request: stored},
		{name: "missing request"},
		{name: "database error", err: storeErr},
		{name: "cancelled request", err: context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if errors.Is(tc.err, context.Canceled) {
				cancel()
			}
			store := mockdb.NewMockSideRequestStore(t)
			store.EXPECT().Request(ctx, "request-id").Return(tc.request, tc.err).Once()
			s := &service{store: store}
			got, err := s.Request(ctx, "request-id")
			require.ErrorIs(t, err, tc.err)
			require.Equal(t, tc.request, got)
		})
	}
}

func TestRequestWithoutDatabase(t *testing.T) {
	got, err := (&service{}).Request(t.Context(), "request-id")
	require.Nil(t, got)
	require.EqualError(t, err, "旁路服务不可用")
	var appErr *apperrors.Error
	require.ErrorAs(t, err, &appErr)
	require.Equal(t, apperrors.Unavailable, appErr.Kind)
}
