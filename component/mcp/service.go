// Package mcp owns MCP configuration and tool discovery use cases.
package mcp

import (
	"context"
	"log"
	"time"

	"github.com/Autumn-27/artex/builder/mcpclient"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
)

const discoveryTimeout = 45 * time.Second
const startupDiscoveryTimeout = 90 * time.Second

type service struct {
	store   db.MCPStore
	factory mcpclient.Factory
}

var _ component.MCP = (*service)(nil)

func New(cfg *config.Config) (component.MCP, error) {
	pg, err := legacydb.Get(cfg)
	if err != nil {
		return nil, err
	}
	return &service{store: db.NewMCPStoreWithDB(pg), factory: mcpclient.NewFactory()}, nil
}

func (s *service) Ready(context.Context) error {
	if s.store == nil {
		return apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
	}
	return nil
}

func (s *service) List(ctx context.Context) ([]dto.MCPServer, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	rows, err := s.store.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]dto.MCPServer, 0, len(rows))
	for _, row := range rows {
		out = append(out, dto.MCPServer(*row))
	}
	return out, nil
}

func (s *service) Save(ctx context.Context, in dto.MCPServer) (int64, error) {
	if err := s.Ready(ctx); err != nil {
		return 0, err
	}
	row := db.MCPServer(in)
	id, err := s.store.Save(ctx, &row)
	if err != nil {
		return 0, err
	}
	// Persist first. Updates and disabled additions do not open any connection.
	if in.ID == 0 && in.Enabled {
		in.ID = id
		discoveryCtx, cancel := context.WithTimeout(ctx, discoveryTimeout)
		if err := s.Discover(discoveryCtx, in); err != nil {
			log.Printf("[mcp] %s 添加后工具发现失败: %v", in.Name, err)
		}
		cancel()
	}
	return id, nil
}

func (s *service) Delete(ctx context.Context, id int64) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	return s.store.Delete(ctx, id)
}

func toolValues(rows []db.MCPTool) []dto.MCPTool {
	if rows == nil {
		return nil
	}
	out := make([]dto.MCPTool, len(rows))
	for i, row := range rows {
		out[i] = dto.MCPTool(row)
	}
	return out
}

func (s *service) Tools(ctx context.Context, id int64) ([]dto.MCPTool, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	rows, err := s.store.Tools(ctx, id)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		return []dto.MCPTool{}, nil
	}
	return toolValues(rows), nil
}

func (s *service) Refresh(ctx context.Context, id int64) ([]dto.MCPTool, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	rows, err := s.store.List(ctx)
	if err != nil {
		return nil, err
	}
	var target *db.MCPServer
	for _, row := range rows {
		if row.ID == id {
			target = row
			break
		}
	}
	if target == nil {
		return nil, apperrors.New(apperrors.NotFound, "MCP 不存在")
	}
	discoveryCtx, cancel := context.WithTimeout(ctx, discoveryTimeout)
	defer cancel()
	if err := s.Discover(discoveryCtx, dto.MCPServer(*target)); err != nil {
		return nil, apperrors.New(apperrors.Upstream, "工具发现失败："+err.Error())
	}
	// Keep the original best-effort reread and null shape after a successful refresh.
	tools, _ := s.store.Tools(ctx, id)
	return toolValues(tools), nil
}

func (s *service) Discover(ctx context.Context, in dto.MCPServer) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	client, err := s.factory.Connect(ctx, in)
	if err != nil {
		return err
	}
	defer client.Close()
	tools, err := client.Tools(ctx)
	if err != nil {
		return err
	}
	rows := make([]db.MCPTool, 0, len(tools))
	for _, tool := range tools {
		rows = append(rows, db.MCPTool{Name: tool.Name(), Description: tool.Description()})
	}
	if err := s.store.SaveTools(ctx, in.ID, rows); err != nil {
		return err
	}
	log.Printf("[mcp] %s 发现 %d 个工具并已缓存", in.Name, len(rows))
	return nil
}

// DiscoverEmpty is invoked once by the lifecycle owner, never by constructors.
func (s *service) DiscoverEmpty(ctx context.Context) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	rows, err := s.store.List(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !row.Enabled || len(row.Tools) > 0 {
			continue
		}
		discoveryCtx, cancel := context.WithTimeout(ctx, startupDiscoveryTimeout)
		if err := s.Discover(discoveryCtx, dto.MCPServer(*row)); err != nil {
			log.Printf("[mcp] 启动自动发现 %s 失败: %v", row.Name, err)
		}
		cancel()
	}
	return nil
}
