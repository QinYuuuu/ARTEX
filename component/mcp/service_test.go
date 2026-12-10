package mcp

import (
	"context"
	"errors"
	"testing"
	"time"

	clientmock "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/mcpclient"
	storemock "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/builder/mcpclient"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func fixture(t *testing.T) (*service, *storemock.MockMCPStore, *clientmock.MockFactory) {
	store := storemock.NewMockMCPStore(t)
	client := clientmock.NewMockFactory(t)
	return &service{store: store, factory: client}, store, client
}

func requireKind(t *testing.T, err error, kind apperrors.Kind) {
	t.Helper()
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, kind, app.Kind)
}

func deadline(t *testing.T, ctx context.Context, max time.Duration) {
	t.Helper()
	end, ok := ctx.Deadline()
	require.True(t, ok)
	require.Positive(t, time.Until(end))
	require.LessOrEqual(t, time.Until(end), max)
}

func TestSaveDiscoversOnlyEnabledAdditions(t *testing.T) {
	for _, tc := range []struct {
		name    string
		id      int64
		enabled bool
		failure error
	}{
		{"disabled", 0, false, nil}, {"update", 7, true, nil}, {"enabled", 0, true, nil}, {"discovery failure", 0, true, errors.New("offline")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, store, client := fixture(t)
			in := dto.MCPServer{ID: tc.id, Name: "test", Transport: "http", Enabled: tc.enabled}
			row := db.MCPServer(in)
			persisted := false
			store.EXPECT().Save(mock.Anything, &row).RunAndReturn(func(context.Context, *db.MCPServer) (int64, error) { persisted = true; return 7, nil }).Once()
			var discoveryCtx context.Context
			if tc.id == 0 && tc.enabled {
				configured := in
				configured.ID = 7
				session := clientmock.NewMockClient(t)
				client.EXPECT().Connect(mock.Anything, configured).RunAndReturn(func(ctx context.Context, _ dto.MCPServer) (mcpclient.Client, error) {
					require.True(t, persisted)
					deadline(t, ctx, discoveryTimeout)
					discoveryCtx = ctx
					if tc.failure != nil {
						return nil, tc.failure
					}
					return session, nil
				}).Once()
				if tc.failure == nil {
					session.EXPECT().Tools(mock.Anything).Return([]actool.CoreTool{descriptionTool{}}, nil).Once()
					committed := false
					store.EXPECT().SaveTools(mock.Anything, int64(7), []db.MCPTool{{Name: "echo", Description: "description"}}).RunAndReturn(func(context.Context, int64, []db.MCPTool) error { committed = true; return nil }).Once()
					session.EXPECT().Close().RunAndReturn(func() error { require.True(t, committed); return nil }).Once()
				}
			}
			id, err := s.Save(t.Context(), in)
			require.NoError(t, err)
			require.EqualValues(t, 7, id)
			if discoveryCtx != nil {
				require.ErrorIs(t, discoveryCtx.Err(), context.Canceled)
			}

		})
	}
}

func TestSaveFailureDoesNotDiscover(t *testing.T) {
	s, store, _ := fixture(t)
	failure := errors.New("write failed")
	store.EXPECT().Save(mock.Anything, mock.Anything).Return(int64(0), failure).Once()
	_, err := s.Save(t.Context(), dto.MCPServer{Enabled: true})
	require.ErrorIs(t, err, failure)
}

func TestDiscoveryClosesSessionOnEveryExit(t *testing.T) {
	for _, stage := range []string{"list", "cache", "success"} {
		t.Run(stage, func(t *testing.T) {
			s, store, client := fixture(t)
			session := clientmock.NewMockClient(t)
			failure := errors.New("failed")
			in := dto.MCPServer{ID: 7}
			client.EXPECT().Connect(mock.Anything, in).Return(session, nil).Once()
			var listErr, cacheErr error
			if stage == "list" {
				listErr = failure
			}
			if stage == "cache" {
				cacheErr = failure
			}
			session.EXPECT().Tools(mock.Anything).Return(nil, listErr).Once()
			if listErr == nil {
				store.EXPECT().SaveTools(mock.Anything, int64(7), []db.MCPTool{}).Return(cacheErr).Once()
			}
			session.EXPECT().Close().Return(errors.New("ignored close failure")).Once()
			err := s.Discover(t.Context(), in)
			if stage == "success" {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, failure)
			}
		})
	}
}

func TestRefreshContracts(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		s, store, _ := fixture(t)
		store.EXPECT().List(mock.Anything).Return(nil, nil).Once()
		_, err := s.Refresh(t.Context(), 7)
		requireKind(t, err, apperrors.NotFound)
	})
	for _, stage := range []string{"connect", "cache", "reread", "empty"} {
		t.Run(stage, func(t *testing.T) {
			s, store, client := fixture(t)
			failure := errors.New("failure")
			row := &db.MCPServer{ID: 7, Name: "disabled", Enabled: false}
			store.EXPECT().List(mock.Anything).Return([]*db.MCPServer{row}, nil).Once()
			session := clientmock.NewMockClient(t)
			client.EXPECT().Connect(mock.Anything, dto.MCPServer(*row)).RunAndReturn(func(ctx context.Context, _ dto.MCPServer) (mcpclient.Client, error) {
				deadline(t, ctx, discoveryTimeout)
				if stage == "connect" {
					return nil, failure
				}
				return session, nil
			}).Once()
			if stage != "connect" {
				session.EXPECT().Tools(mock.Anything).Return(nil, nil).Once()
				var cacheErr error
				if stage == "cache" {
					cacheErr = failure
				}
				store.EXPECT().SaveTools(mock.Anything, int64(7), []db.MCPTool{}).Return(cacheErr).Once()
				session.EXPECT().Close().Return(nil).Once()
				if stage != "cache" {
					var readErr error
					if stage == "reread" {
						readErr = failure
					}
					store.EXPECT().Tools(mock.Anything, int64(7)).Return(nil, readErr).Once()
				}
			}
			out, err := s.Refresh(t.Context(), 7)
			if stage == "cache" || stage == "connect" {
				requireKind(t, err, apperrors.Upstream)
				require.EqualError(t, err, "工具发现失败：failure")
			} else {
				require.NoError(t, err)
				require.Nil(t, out)
			}
		})
	}
}

func TestStartupDiscoveryIsSequentialAndBestEffort(t *testing.T) {
	s, store, client := fixture(t)
	rows := []*db.MCPServer{{ID: 1}, {ID: 2, Enabled: true, Tools: []string{"cached"}}, {ID: 3, Enabled: true}, {ID: 4, Enabled: true}}
	store.EXPECT().List(mock.Anything).Return(rows, nil).Once()
	var contexts []context.Context
	client.EXPECT().Connect(mock.Anything, dto.MCPServer(*rows[2])).RunAndReturn(func(ctx context.Context, _ dto.MCPServer) (mcpclient.Client, error) {
		deadline(t, ctx, startupDiscoveryTimeout)
		contexts = append(contexts, ctx)
		return nil, errors.New("offline")
	}).Once()
	session := clientmock.NewMockClient(t)
	client.EXPECT().Connect(mock.Anything, dto.MCPServer(*rows[3])).RunAndReturn(func(ctx context.Context, _ dto.MCPServer) (mcpclient.Client, error) {
		require.Len(t, contexts, 1)
		require.ErrorIs(t, contexts[0].Err(), context.Canceled)
		contexts = append(contexts, ctx)
		return session, nil
	}).Once()
	session.EXPECT().Tools(mock.Anything).Return(nil, nil).Once()
	store.EXPECT().SaveTools(mock.Anything, int64(4), []db.MCPTool{}).Return(nil).Once()
	session.EXPECT().Close().Return(nil).Once()
	require.NoError(t, s.DiscoverEmpty(t.Context()))
	require.ErrorIs(t, contexts[1].Err(), context.Canceled)
}

func TestReadShapesAndUnavailable(t *testing.T) {
	s, store, _ := fixture(t)
	store.EXPECT().List(mock.Anything).Return(nil, nil).Once()
	rows, err := s.List(t.Context())
	require.NoError(t, err)
	require.NotNil(t, rows)
	require.Empty(t, rows)
	store.EXPECT().Tools(mock.Anything, int64(7)).Return(nil, nil).Once()
	tools, err := s.Tools(t.Context(), 7)
	require.NoError(t, err)
	require.NotNil(t, tools)
	require.Empty(t, tools)
	failure := errors.New("database failure")
	store.EXPECT().Delete(mock.Anything, int64(7)).Return(failure).Once()
	require.ErrorIs(t, s.Delete(t.Context(), 7), failure)
	store.EXPECT().List(mock.Anything).Return(nil, failure).Once()
	_, err = s.Refresh(t.Context(), 7)
	require.ErrorIs(t, err, failure)
	offline := &service{}
	requireKind(t, offline.Ready(t.Context()), apperrors.Unavailable)
	_, err = offline.Save(t.Context(), dto.MCPServer{})
	requireKind(t, err, apperrors.Unavailable)
	_, err = offline.List(t.Context())
	requireKind(t, err, apperrors.Unavailable)
	_, err = offline.Tools(t.Context(), 7)
	requireKind(t, err, apperrors.Unavailable)
	_, err = offline.Refresh(t.Context(), 7)
	requireKind(t, err, apperrors.Unavailable)
	requireKind(t, offline.Delete(t.Context(), 7), apperrors.Unavailable)
	requireKind(t, offline.Discover(t.Context(), dto.MCPServer{}), apperrors.Unavailable)
	requireKind(t, offline.DiscoverEmpty(t.Context()), apperrors.Unavailable)
}

// Only metadata is needed here; no executable tool is invoked.
type descriptionTool struct{ actool.CoreTool }

func (descriptionTool) Name() string { return "echo" }

func (descriptionTool) Description() string { return "description" }
