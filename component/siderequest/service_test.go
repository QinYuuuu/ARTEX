package siderequest

import (
	"context"
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/config"
	legacy "github.com/Autumn-27/artex/internal/compat/siderequest"
	"github.com/Autumn-27/artex/internal/lifecycle"
	sideruntime "github.com/Autumn-27/artex/internal/runtime/siderequest"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/Autumn-27/norma/llm"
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
	ready := true
	snapshot := &dto.SideQuestionSnapshot{RunID: 1}
	release, err := legacy.Register(cfg, t.Context(), legacy.Bindings{
		ReadyFunc:          func() bool { return ready },
		LatestSnapshotFunc: func(dto.SideQuestionParent) *dto.SideQuestionSnapshot { return snapshot },
		CheckModelFunc:     func(dto.SideQuestionModel) error { return nil },
		RunsFunc:           func() *sideruntime.State { return runs },
		ProviderFunc:       func(dto.SideQuestionModel) (llm.Provider, error) { return nil, nil },
		RunFunc: func(context.Context, context.CancelFunc, dto.SideRequest, dto.SideQuestionParent, llm.Provider, dto.SideQuestionSnapshot, string) {
		},
	})
	require.NoError(t, err)
	t.Cleanup(release)
	_, err = New(cfg)
	require.ErrorContains(t, err, "task runtime is not initialized")
	registry := &taskruntime.Registry{}
	releaseTasks, err := taskruntime.Bind(cfg, registry, nil)
	require.NoError(t, err)
	t.Cleanup(releaseTasks)
	first, err := New(cfg)
	require.NoError(t, err)
	second, err := New(cfg)
	require.NoError(t, err)
	for _, component := range []*service{first.(*service), second.(*service)} {
		require.Same(t, registry, component.registry)
		require.Same(t, runs, component.runs)
		require.True(t, component.Runtime.Ready())
		require.Same(t, snapshot, component.Runtime.LatestSnapshot(dto.SideQuestionParent{}))
	}
	ready = false
	snapshot = &dto.SideQuestionSnapshot{RunID: 2}
	for _, component := range []*service{first.(*service), second.(*service)} {
		require.False(t, component.Runtime.Ready())
		require.Same(t, snapshot, component.Runtime.LatestSnapshot(dto.SideQuestionParent{}))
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
