// Package tool owns tool catalog validation and management use cases.
package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"

	"github.com/Autumn-27/artex/builder/python"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	toolruntime "github.com/Autumn-27/artex/internal/runtime/tool"
)

const pythonSetting = "python_interpreter"

var toolKey = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

type defaultCatalog interface {
	Defaults(string) (dto.ToolDefaults, bool)
}

type service struct {
	store        db.ToolStore
	settings     db.SettingsStore
	statistics   db.StatisticsStore
	archives     db.TaskArchiveStore
	catalog      defaultCatalog
	tester       toolruntime.Tester
	detectPython func() string
}

func New(cfg *config.Config) (component.Tool, error) {
	catalog, tester, err := toolruntime.Lookup(cfg)
	if err != nil {
		return nil, fmt.Errorf("create tool component: %w", err)
	}
	return &service{
		store: db.NewToolStore(), settings: db.NewSettingsStore(), statistics: db.NewStatisticsStore(), archives: db.NewTaskArchiveStore(),
		catalog: catalog, tester: tester, detectPython: python.Detect,
	}, nil
}

func (s *service) Ready(context.Context) error {
	if s.store == nil {
		return apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
	}
	return nil
}

func tool(t *db.Tool) dto.Tool {
	return dto.Tool{Key: t.Key, System: t.System, Description: t.Description, Schema: t.Schema,
		Agents: t.Agents, Enabled: t.Enabled, Kind: t.Kind, Exec: t.Exec, Deferred: t.Deferred, Calls: t.Calls}
}

func (s *service) List(ctx context.Context) ([]dto.Tool, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	rows, err := s.store.ListTools(ctx)
	if err != nil {
		return nil, err
	}
	counts, countErr := s.toolUsageCounts()
	if countErr != nil {
		log.Printf("[tools] 读取调用统计失败: %v", countErr)
	}
	out := make([]dto.Tool, 0, len(rows))
	for _, row := range rows {
		item := tool(row)
		if countErr == nil {
			item.Calls = counts[item.Key]
		}
		out = append(out, item)
	}
	return out, nil
}

// PrepareUpdate preserves the lookup/permission checks before request decoding.
func (s *service) PrepareUpdate(ctx context.Context, key string, custom bool) (dto.Tool, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.Tool{}, err
	}
	current, err := s.store.GetTool(ctx, key)
	if err != nil {
		return dto.Tool{}, err
	}
	if custom && (current == nil || current.System) {
		return dto.Tool{}, apperrors.New(apperrors.Invalid, "只能编辑自定义工具")
	}
	if current == nil {
		return dto.Tool{}, apperrors.New(apperrors.NotFound, "工具不存在: "+key)
	}
	return tool(current), nil
}

func (s *service) Update(ctx context.Context, current dto.Tool, in dto.ToolUpdate) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	agents, _ := json.Marshal(in.Agents)
	return s.store.UpdateTool(ctx, current.Key, in.Description, in.Schema, agents, in.Enabled)
}

// ValidCustomKey checks the normalized key shared by the API and host tools.
func ValidCustomKey(key string) bool { return toolKey.MatchString(key) }

func ValidCustomKind(kind string) bool {
	switch kind {
	case "command", "script", "http", "shell":
		return true
	}
	return false
}

func validateCustom(in dto.CustomToolInput) error {
	if !ValidCustomKind(in.Kind) {
		return apperrors.New(apperrors.Invalid, "kind 需为 command / script / http / shell")
	}
	if in.Kind == "http" && !HasSchemaProps(in.Schema) {
		return apperrors.New(apperrors.Invalid, "http 工具必须提供参数 JSON Schema(不能留空)")
	}
	return nil
}

func HasSchemaProps(raw json.RawMessage) bool {
	var schema map[string]any
	if json.Unmarshal(raw, &schema) != nil {
		return false
	}
	props, _ := schema["properties"].(map[string]any)
	return len(props) > 0
}

func customRecord(key string, in dto.CustomToolInput) *db.Tool {
	return &db.Tool{Key: key, Description: in.Description, Schema: in.Schema, Agents: in.Agents, Enabled: in.Enabled, Kind: in.Kind, Exec: in.Exec, Deferred: in.Deferred}
}

func (s *service) CreateCustom(ctx context.Context, in dto.CustomToolInput) (string, error) {
	if err := s.Ready(ctx); err != nil {
		return "", err
	}
	in.Key = strings.TrimSpace(in.Key)
	if !ValidCustomKey(in.Key) {
		return "", apperrors.New(apperrors.Invalid, "key 需小写字母开头，仅含小写字母/数字/下划线")
	}
	if err := validateCustom(in); err != nil {
		return "", err
	}
	// Preserve the original best-effort duplicate lookup; the database remains authoritative.
	if current, _ := s.store.GetTool(ctx, in.Key); current != nil {
		return "", apperrors.New(apperrors.Conflict, "该 key 已存在(内置或自定义工具)")
	}
	if err := s.store.CreateCustomTool(ctx, customRecord(in.Key, in)); err != nil {
		return "", err
	}
	return in.Key, nil
}

func (s *service) UpdateCustom(ctx context.Context, current dto.Tool, in dto.CustomToolInput) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	if current.System {
		return apperrors.New(apperrors.Invalid, "只能编辑自定义工具")
	}
	if err := validateCustom(in); err != nil {
		return err
	}
	return s.store.UpdateCustomTool(ctx, customRecord(current.Key, in))
}

func (s *service) DeleteCustom(ctx context.Context, key string) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	return s.store.DeleteCustomTool(ctx, key)
}

func (s *service) Reset(ctx context.Context, key string) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	defaults, ok := s.catalog.Defaults(key)
	if !ok {
		return apperrors.New(apperrors.NotFound, "非内置工具或不存在: "+key)
	}
	agents, _ := json.Marshal(defaults.Agents)
	return s.store.UpsertToolForce(ctx, defaults.Key, defaults.Description, defaults.Schema, agents)
}

func (s *service) DetectPython(ctx context.Context) (string, error) {
	path := s.detectPython()
	if path == "" {
		return "", apperrors.New(apperrors.NotFound, "未检测到 python(python3/python 均不在 PATH)")
	}
	if err := s.Ready(ctx); err != nil {
		return "", err
	}
	if err := s.settings.SetSetting(pythonSetting, path); err != nil {
		return "", err
	}
	return path, nil
}

func (s *service) TestCustom(ctx context.Context, in dto.ToolTestInput) (dto.ToolTestResult, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.ToolTestResult{}, err
	}
	switch in.Kind {
	case "command", "script", "http":
	case "shell":
		return dto.ToolTestResult{}, apperrors.New(apperrors.Invalid, "shell 类型工具是 bash 环境声明，无可执行内容")
	default:
		return dto.ToolTestResult{}, apperrors.New(apperrors.Invalid, "未知工具类型: "+in.Kind)
	}
	if in.Params == nil {
		in.Params = map[string]any{}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	return s.tester.Test(ctx, in), nil
}

func (s *service) toolUsageCounts() (map[string]int, error) {
	out, err := s.statistics.ToolUsageCounts()
	if err != nil {
		return nil, err
	}
	archived, err := s.archives.ArchivedTaskAggregates()
	if err != nil {
		return nil, err
	}
	for _, aggregate := range archived {
		for key, calls := range aggregate.Tools {
			out[key] += calls
		}
	}
	return out, nil
}
