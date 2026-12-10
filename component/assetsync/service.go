// Package assetsync owns source configuration and partial-success asset imports.
package assetsync

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Autumn-27/artex/builder/scopesentry"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	mcpcomponent "github.com/Autumn-27/artex/component/mcp"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
)

const scopeSentryMCPName = "ScopeSentry"
const syncMaxPerType = 5000
const syncDefaultPage = 100

type service struct {
	sources   db.MCPStore
	assets    db.AssetStore
	companies db.CompanyStore
	factory   scopesentry.Factory
	discover  func(context.Context, dto.MCPServer) error
}

var _ component.AssetSync = (*service)(nil)

func New(cfg *config.Config) (component.AssetSync, error) {
	pg, err := legacydb.Get(cfg)
	if err != nil {
		return nil, err
	}
	mcp, err := mcpcomponent.New(cfg)
	if err != nil {
		return nil, err
	}
	s := &service{sources: db.NewMCPStoreWithDB(pg), factory: scopesentry.NewFactory(), discover: mcp.Discover}
	if pg != nil {
		s.assets = db.NewAssetStoreWithDB(pg)
		s.companies = db.NewCompanyStoreWithDB(pg)
	}
	return s, nil
}

func (s *service) Ready(context.Context) error {
	if s.sources == nil {
		return apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
	}
	return nil
}

func (s *service) source(ctx context.Context) (*db.MCPServer, error) {
	all, err := s.sources.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range all {
		if row.Name == scopeSentryMCPName {
			return row, nil
		}
	}
	return nil, nil
}

func (s *service) connect(ctx context.Context) (scopesentry.Client, error) {
	m, err := s.source(ctx)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, fmt.Errorf("数据源 %s 不存在，请先创建", scopeSentryMCPName)
	}
	if m.URL == "" {
		return nil, fmt.Errorf("数据源 %s 未配置 URL，请先配置", scopeSentryMCPName)
	}
	return s.factory.Connect(ctx, dto.MCPServer(*m))
}

func envHasValue(raw json.RawMessage) bool {
	out := map[string]string{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	for _, value := range out {
		if strings.TrimSpace(value) != "" {
			return true
		}
	}
	return false
}

func (s *service) Status(ctx context.Context) (dto.AssetSyncStatus, error) {
	out := dto.AssetSyncStatus{Tools: []string{}}
	if err := s.Ready(ctx); err != nil {
		return out, err
	}
	m, err := s.source(ctx)
	if err != nil {
		return out, err
	}
	if m == nil {
		return out, nil
	}
	out.Exists = true
	out.Configured = m.URL != "" && envHasValue(m.Env)
	out.Enabled = m.Enabled
	out.URL = &m.URL
	if m.Tools != nil {
		out.Tools = m.Tools
	}
	if out.Configured && m.Enabled {
		probeCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		if client, err := s.factory.Connect(probeCtx, dto.MCPServer(*m)); err == nil {
			defer client.Close()
			out.Reachable = client.Probe(probeCtx) == nil
		}
	}
	return out, nil
}

func (s *service) Configure(ctx context.Context, in dto.AssetSyncDatasource) (dto.AssetSyncDatasourceResult, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.AssetSyncDatasourceResult{}, err
	}
	in.URL = strings.TrimSpace(in.URL)
	in.APIKey = strings.TrimSpace(in.APIKey)
	m, err := s.source(ctx)
	if err != nil {
		return dto.AssetSyncDatasourceResult{}, err
	}
	if m == nil {
		m = &db.MCPServer{Name: scopeSentryMCPName, Transport: "http", Env: json.RawMessage(`{"X-API-Key":""}`)}
	}
	if in.URL != "" {
		m.URL = in.URL
	}
	if in.APIKey != "" {
		m.Env, _ = json.Marshal(map[string]string{"X-API-Key": in.APIKey})
	}
	m.Enabled = m.URL != "" && envHasValue(m.Env)
	id, err := s.sources.Save(ctx, m)
	if err != nil {
		return dto.AssetSyncDatasourceResult{}, err
	}
	m.ID = id
	if m.Enabled {
		discoveryCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		_ = s.discover(discoveryCtx, dto.MCPServer(*m))
		cancel()
	}
	return dto.AssetSyncDatasourceResult{ID: id, Enabled: m.Enabled}, nil
}

func upstream(err error) error {
	if err == nil {
		return nil
	}
	return apperrors.New(apperrors.Upstream, err.Error())
}

func (s *service) Projects(ctx context.Context, in dto.AssetSyncQuery) (dto.AssetSyncProjects, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.AssetSyncProjects{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	client, err := s.connect(ctx)
	if err != nil {
		return dto.AssetSyncProjects{}, upstream(err)
	}
	defer client.Close()
	out, err := client.Projects(ctx, in)
	return out, upstream(err)
}

func (s *service) Tasks(ctx context.Context, in dto.AssetSyncQuery) (dto.AssetSyncTasks, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.AssetSyncTasks{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	client, err := s.connect(ctx)
	if err != nil {
		return dto.AssetSyncTasks{}, upstream(err)
	}
	defer client.Close()
	out, err := client.Tasks(ctx, in)
	return out, upstream(err)
}
