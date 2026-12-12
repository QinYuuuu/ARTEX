package assetsync

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	clientmock "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/mcpclient"
	dbmock "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/builder/mcpclient"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func fixture(t *testing.T) (*service, *dbmock.MockMCPStore, *dbmock.MockAssetStore, *dbmock.MockCompanyStore) {
	sources := dbmock.NewMockMCPStore(t)
	assets := dbmock.NewMockAssetStore(t)
	companies := dbmock.NewMockCompanyStore(t)
	s := &service{sources: sources, assets: assets, companies: companies, factory: clientmock.NewMockFactory(t), discover: func(context.Context, dto.MCPServer) error { t.Fatal("unexpected discovery"); return nil }}
	return s, sources, assets, companies
}
func assertKind(t *testing.T, err error, kind apperrors.Kind) {
	t.Helper()
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, kind, app.Kind)
}
func assertDeadline(t *testing.T, ctx context.Context, limit time.Duration) {
	t.Helper()
	deadline, ok := ctx.Deadline()
	require.True(t, ok)
	require.Positive(t, time.Until(deadline))
	require.LessOrEqual(t, time.Until(deadline), limit)
}
func sourceRow() *db.MCPServer {
	return &db.MCPServer{ID: 7, Name: scopeSentryMCPName, Transport: "http", URL: "http://source", Env: json.RawMessage(`{"X-API-Key":"key"}`), Enabled: true}
}
func TestStatusProbeAndCachedTools(t *testing.T) {
	for _, mode := range []string{"missing", "unconfigured", "disabled", "unreachable", "probe failure", "reachable"} {
		t.Run(mode, func(t *testing.T) {
			s, sources, _, _ := fixture(t)
			row := sourceRow()
			row.Tools = []string{"cached"}
			var rows []*db.MCPServer
			if mode != "missing" {
				rows = []*db.MCPServer{row}
			}
			if mode == "unconfigured" {
				row.Env = json.RawMessage(`{"Authorization":"  "}`)
				row.URL = ""
			}
			if mode == "disabled" {
				row.Enabled = false
			}
			sources.EXPECT().List(mock.Anything).Return(rows, nil).Once()
			var probeCtx context.Context
			if mode == "unreachable" || mode == "probe failure" || mode == "reachable" {
				client := clientmock.NewMockScopeSentryClient(t)
				expectClient(t, s, dto.MCPServer(*row), func(ctx context.Context, _ dto.MCPServer) (mcpclient.ScopeSentryClient, error) {
					assertDeadline(t, ctx, 12*time.Second)
					probeCtx = ctx
					if mode == "unreachable" {
						return nil, errors.New("offline")
					}
					return client, nil
				})
				if mode != "unreachable" {
					var err error
					if mode == "probe failure" {
						err = errors.New("list failed")
					}
					client.EXPECT().Probe(mock.Anything).Return(err).Once()
					client.EXPECT().Close().Return(nil).Once()
				}
			}
			out, err := s.Status(t.Context())
			require.NoError(t, err)
			require.Equal(t, mode == "reachable", out.Reachable)
			if mode == "missing" {
				require.Nil(t, out.URL)
				require.NotNil(t, out.Tools)
				require.Empty(t, out.Tools)
			} else {
				require.NotNil(t, out.URL)
				require.Equal(t, row.URL, *out.URL)
				require.Equal(t, []string{"cached"}, out.Tools)
			}
			if probeCtx != nil {
				require.ErrorIs(t, probeCtx.Err(), context.Canceled)
			}
		})
	}
}
func TestConfigurePreservesCredentialsAndCommitsBeforeDiscovery(t *testing.T) {
	for _, replaceKey := range []bool{false, true} {
		s, sources, _, _ := fixture(t)
		row := sourceRow()
		row.Env = json.RawMessage(`{"Authorization":"old","Extra":"keep"}`)
		sources.EXPECT().List(mock.Anything).Return([]*db.MCPServer{row}, nil).Once()
		persisted := false
		var saved *db.MCPServer
		sources.EXPECT().Save(mock.Anything, mock.Anything).RunAndReturn(func(_ context.Context, m *db.MCPServer) (int64, error) {
			require.Equal(t, "http://new", m.URL)
			require.True(t, m.Enabled)
			if replaceKey {
				require.JSONEq(t, `{"X-API-Key":"new-key"}`, string(m.Env))
			} else {
				require.JSONEq(t, `{"Authorization":"old","Extra":"keep"}`, string(m.Env))
			}
			persisted = true
			saved = m
			return 7, nil
		}).Once()
		var discoveryCtx context.Context
		s.discover = func(ctx context.Context, in dto.MCPServer) error {
			require.True(t, persisted)
			require.Equal(t, dto.MCPServer(*saved), in)
			assertDeadline(t, ctx, 30*time.Second)
			discoveryCtx = ctx
			return errors.New("ignored discovery failure")
		}
		in := dto.AssetSyncDatasource{URL: " http://new ", APIKey: "  "}
		if replaceKey {
			in.APIKey = " new-key "
		}
		out, err := s.Configure(t.Context(), in)
		require.NoError(t, err)
		require.Equal(t, dto.AssetSyncDatasourceResult{ID: 7, Enabled: true}, out)
		require.ErrorIs(t, discoveryCtx.Err(), context.Canceled)
	}
	s, sources, _, _ := fixture(t)
	sources.EXPECT().List(mock.Anything).Return(nil, nil).Once()
	sources.EXPECT().Save(mock.Anything, &db.MCPServer{Name: scopeSentryMCPName, Transport: "http", Env: json.RawMessage(`{"X-API-Key":""}`)}).Return(int64(9), nil).Once()
	out, err := s.Configure(t.Context(), dto.AssetSyncDatasource{})
	require.NoError(t, err)
	require.Equal(t, dto.AssetSyncDatasourceResult{ID: 9}, out)
}
func TestListFailuresCloseClientsAndClassifyErrors(t *testing.T) {
	for _, tasks := range []bool{false, true} {
		s, sources, _, _ := fixture(t)
		row := sourceRow()
		row.Enabled = false
		sources.EXPECT().List(mock.Anything).Return([]*db.MCPServer{row}, nil).Once()
		client := clientmock.NewMockScopeSentryClient(t)
		var requestCtx context.Context
		expectClient(t, s, dto.MCPServer(*row), func(ctx context.Context, _ dto.MCPServer) (mcpclient.ScopeSentryClient, error) {
			assertDeadline(t, ctx, time.Minute)
			requestCtx = ctx
			return client, nil
		})
		query := dto.AssetSyncQuery{Page: 2, Size: 17, Search: "query"}
		failure := errors.New("remote failed")
		if tasks {
			client.EXPECT().Tasks(mock.Anything, query).Return(dto.AssetSyncTasks{}, failure).Once()
		} else {
			client.EXPECT().Projects(mock.Anything, query).Return(dto.AssetSyncProjects{}, failure).Once()
		}
		client.EXPECT().Close().Return(nil).Once()
		var err error
		if tasks {
			_, err = s.Tasks(t.Context(), query)
		} else {
			_, err = s.Projects(t.Context(), query)
		}
		assertKind(t, err, apperrors.Upstream)
		require.EqualError(t, err, "remote failed")
		require.ErrorIs(t, requestCtx.Err(), context.Canceled)
	}
	for _, row := range []*db.MCPServer{nil, {Name: scopeSentryMCPName}} {
		s, sources, _, _ := fixture(t)
		var rows []*db.MCPServer
		if row != nil {
			rows = []*db.MCPServer{row}
		}
		sources.EXPECT().List(mock.Anything).Return(rows, nil).Once()
		_, err := s.Tasks(t.Context(), dto.AssetSyncQuery{})
		assertKind(t, err, apperrors.Upstream)
	}
}
func TestValidationAndUnavailable(t *testing.T) {
	s, _, _, _ := fixture(t)
	_, err := s.Run(t.Context(), dto.AssetSyncInput{Dimension: "other"})
	assertKind(t, err, apperrors.Invalid)
	_, err = s.Run(t.Context(), dto.AssetSyncInput{Dimension: "project"})
	assertKind(t, err, apperrors.Invalid)
	offline := &service{}
	_, err = offline.Status(t.Context())
	assertKind(t, err, apperrors.Unavailable)
	_, err = offline.Configure(t.Context(), dto.AssetSyncDatasource{})
	assertKind(t, err, apperrors.Unavailable)
	_, err = offline.Projects(t.Context(), dto.AssetSyncQuery{})
	assertKind(t, err, apperrors.Unavailable)
	_, err = offline.Tasks(t.Context(), dto.AssetSyncQuery{})
	assertKind(t, err, apperrors.Unavailable)
	_, err = offline.Run(t.Context(), dto.AssetSyncInput{})
	assertKind(t, err, apperrors.Unavailable)
}

func expectClient(t *testing.T, s *service, want dto.MCPServer, connect func(context.Context, dto.MCPServer) (mcpclient.ScopeSentryClient, error)) {
	t.Helper()
	factory := clientmock.NewMockFactory(t)
	s.factory = factory
	factory.EXPECT().ConnectScopeSentry(mock.Anything, want).RunAndReturn(connect).Once()
}
