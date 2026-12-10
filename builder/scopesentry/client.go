// Package scopesentry adapts the ScopeSentry MCP read protocol.
package scopesentry

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/mcphttp"
)

// Factory opens request-scoped clients using the latest source configuration.
type Factory interface {
	Connect(context.Context, dto.MCPServer) (Client, error)
}

type Client interface {
	Probe(context.Context) error
	Projects(context.Context, dto.AssetSyncQuery) (dto.AssetSyncProjects, error)
	Tasks(context.Context, dto.AssetSyncQuery) (dto.AssetSyncTasks, error)
	Project(context.Context, string) (dto.ScopeSentryProject, error)
	Assets(context.Context, dto.ScopeSentryAssetQuery) ([]json.RawMessage, error)
	Close() error
}

type factory struct{}

type client struct{ remote *mcphttp.Client }

var _ Client = (*client)(nil)

func NewFactory() Factory { return &factory{} }

// Connect opens one HTTP client; the caller closes it after the last use.
func (f *factory) Connect(ctx context.Context, in dto.MCPServer) (Client, error) {
	headers := map[string]string{}
	if len(in.Env) > 0 {
		_ = json.Unmarshal(in.Env, &headers)
	}
	// ScopeSentry historically always uses HTTP, regardless of the stored transport.
	remote, err := mcphttp.New(ctx, in.Name, in.URL, headers, in.Insecure)
	if err != nil {
		return nil, err
	}
	return &client{remote: remote}, nil
}

func (c *client) Close() error { return c.remote.Close() }

func (c *client) Probe(ctx context.Context) error { _, err := c.remote.Tools(ctx); return err }

func listArgs(in dto.AssetSyncQuery) map[string]any {
	args := map[string]any{"pageIndex": in.Page, "pageSize": in.Size}
	if in.Search != "" {
		args["search"] = in.Search
	}
	return args
}

func (c *client) Projects(ctx context.Context, in dto.AssetSyncQuery) (dto.AssetSyncProjects, error) {
	text, err := c.remote.Call(ctx, "list_projects_data", listArgs(in))
	if err != nil {
		return dto.AssetSyncProjects{}, fmt.Errorf("list_projects_data 失败: %w", err)
	}
	var env struct {
		Result map[string]json.RawMessage `json:"result"`
		Tag    map[string]int             `json:"tag"`
	}
	if err := json.Unmarshal([]byte(text), &env); err != nil {
		return dto.AssetSyncProjects{}, fmt.Errorf("解析项目列表失败: %w", err)
	}
	projects := json.RawMessage("[]")
	if raw, ok := env.Result["All"]; ok && len(raw) > 0 {
		projects = raw
	}
	return dto.AssetSyncProjects{Projects: projects, Tag: env.Tag}, nil
}

func (c *client) Tasks(ctx context.Context, in dto.AssetSyncQuery) (dto.AssetSyncTasks, error) {
	text, err := c.remote.Call(ctx, "list_tasks", listArgs(in))
	if err != nil {
		return dto.AssetSyncTasks{}, fmt.Errorf("list_tasks 失败: %w", err)
	}
	var env struct {
		List json.RawMessage `json:"list"`
	}
	if err := json.Unmarshal([]byte(text), &env); err != nil {
		return dto.AssetSyncTasks{}, fmt.Errorf("解析任务列表失败: %w", err)
	}
	tasks := env.List
	if len(tasks) == 0 {
		tasks = json.RawMessage("[]")
	}
	return dto.AssetSyncTasks{Tasks: tasks}, nil
}

func (c *client) Project(ctx context.Context, id string) (dto.ScopeSentryProject, error) {
	text, err := c.remote.Call(ctx, "get_project", map[string]any{"id": id})
	if err != nil {
		return dto.ScopeSentryProject{}, err
	}
	var out dto.ScopeSentryProject
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		return dto.ScopeSentryProject{}, err
	}
	return out, nil
}

func (c *client) Assets(ctx context.Context, in dto.ScopeSentryAssetQuery) ([]json.RawMessage, error) {
	args := map[string]any{"asset_type": in.Type, "pageIndex": in.Page, "pageSize": in.Size}
	if len(in.Filter) > 0 {
		args["filter"] = in.Filter
	}
	text, err := c.remote.Call(ctx, "list_assets", args)
	if err != nil {
		return nil, err
	}
	var env struct {
		List []json.RawMessage `json:"list"`
	}
	if err := json.Unmarshal([]byte(text), &env); err != nil {
		return nil, err
	}
	return env.List, nil
}
