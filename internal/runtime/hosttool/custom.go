package hosttool

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/Autumn-27/artex/builder/python"
	tooldef "github.com/Autumn-27/artex/builder/tool"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	trafficruntime "github.com/Autumn-27/artex/internal/runtime/traffic"
	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
)

// 本文件实现自定义工具执行器(docs/自定义工具设计.md)。system=false 的 tools 行按
// kind 分派:command(渲染命令→复用 Bash 底层 run)、script(仅 Python;写临时文件、
// stdin=参数 JSON + env TOOL_*、用配置的解释器)、http(原生请求+可设代理)。这些工具
// 像流量/编排工具一样 seed 不需要(它们本就在 tools 表),经 Provider.Tools 注入、按绑定过滤。

type CustomRunner struct {
	Dir   string
	Proxy trafficruntime.AgentProxy
}

// NewCustomRunner uses the same working directory and live proxy for agent runs and tool tests.
func NewCustomRunner(cfg *config.Config) (CustomRunner, error) {
	proxy, err := trafficruntime.Lookup(cfg)
	if err != nil {
		return CustomRunner{}, err
	}
	return CustomRunner{Dir: cfg.DataDir, Proxy: proxy}, nil
}

// ---------- exec 规格 ----------

type commandExec struct {
	Command   string `json:"command"`
	TimeoutMs int    `json:"timeout_ms"`
}
type scriptExec struct {
	Code      string `json:"code"`
	TimeoutMs int    `json:"timeout_ms"`
}

func timeoutOr(ms, def int) time.Duration {
	if ms <= 0 {
		return time.Duration(def) * time.Millisecond
	}
	return time.Duration(ms) * time.Millisecond
}

// ---------- 通用工具构造 ----------

// Tools reads a single catalog snapshot so callable tools and deferred
// bindings cannot come from different revisions.
func (s CustomRunner) Tools(store db.ToolStore) ([]actool.CoreTool, map[string][]string, error) {
	rows, err := store.ListCustomTools()
	if err != nil {
		return nil, nil, err
	}
	out := make([]actool.CoreTool, 0, len(rows))
	deferred := map[string][]string{}
	for _, t := range rows {
		if t.Kind != "shell" {
			out = append(out, s.buildCustomTool(t))
		}
		if t.Deferred && t.Enabled {
			deferred[t.Key] = t.Agents
		}
	}
	return out, deferred, nil
}

// buildCustomTool turns one custom-tool row into a CoreTool. Empty schema → a thin
// {args:string} (薄壳工具), so command/http templates can use {args}.
func (s CustomRunner) buildCustomTool(t *db.Tool) actool.CoreTool {
	schema := ensureSchema(t.Schema)
	key, kind, execRaw := t.Key, t.Kind, t.Exec
	run := func(ctx context.Context, in json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
		var params map[string]any
		if len(in) > 0 {
			_ = json.Unmarshal(in, &params)
		}
		if params == nil {
			params = map[string]any{}
		}
		return s.run(ctx, kind, key, execRaw, params, tc)
	}
	return actool.Build(actool.Spec{
		Name: key, Description: t.Description, Schema: schema,
		Permissions: func(context.Context, json.RawMessage, permission.Context) permission.Decision {
			return permission.Allowed()
		},
		Run: run,
	})
}

// ensureSchema returns the tool's schema, or a thin {args:string} when none given.
func ensureSchema(raw json.RawMessage) map[string]any {
	var m map[string]any
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &m)
	}
	props, _ := m["properties"].(map[string]any)
	if len(props) > 0 {
		return m
	}
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"args": map[string]any{"type": "string", "description": "命令/参数(自由文本)"},
		},
	}
}

// ---------- command:渲染命令 → 复用 Bash 底层 run ----------

func (s CustomRunner) runCommandTool(ctx context.Context, execRaw json.RawMessage, params map[string]any, tc *actool.ToolContext) (actool.Result, error) {
	var spec commandExec
	_ = json.Unmarshal(execRaw, &spec)
	if strings.TrimSpace(spec.Command) == "" {
		return actool.Errorf("command 为空"), nil
	}
	cmd := tooldef.RenderCommand(spec.Command, params)
	// 复用 Bash 也在用的底层 run(经 Bash CoreTool.Call):自动继承安全 floor/超时/
	// 代理 env/输出溢出。工具与 Bash 平级、共用底层,不经过 Bash 这个工具让模型调。
	bashIn, _ := json.Marshal(map[string]any{"command": cmd})
	if spec.TimeoutMs > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeoutOr(spec.TimeoutMs, 120000))
		defer cancel()
	}
	return actool.NewBash().Call(ctx, bashIn, tc)
}

// ---------- script(仅 Python):临时文件 + stdin JSON + env ----------

func (s CustomRunner) runScriptTool(ctx context.Context, key string, execRaw json.RawMessage, params map[string]any, tc *actool.ToolContext) (actool.Result, error) {
	var spec scriptExec
	_ = json.Unmarshal(execRaw, &spec)
	if strings.TrimSpace(spec.Code) == "" {
		return actool.Errorf("script code 为空"), nil
	}
	interp := python.NewInterpreter().Resolve()
	if interp == "" {
		return actool.Errorf("未配置且未检测到 python 解释器(在系统配置里设置)"), nil
	}
	workDir := s.Dir
	var sessionEnv []string
	if tc != nil {
		if tc.WorkingDir != "" {
			workDir = tc.WorkingDir
		}
		sessionEnv = tc.Env
	}
	input, env := tooldef.ScriptInput(params)
	body, err := python.Execute(ctx, interp, python.Script{
		Key: key, Code: spec.Code, WorkingDir: workDir, Stdin: input,
		Env: slices.Concat(sessionEnv, env), Timeout: timeoutOr(spec.TimeoutMs, 120000),
	})
	return customResult(tc, body, err)
}

func (s CustomRunner) runHTTPTool(ctx context.Context, execRaw json.RawMessage, params map[string]any, tc *actool.ToolContext) (actool.Result, error) {
	var spec tooldef.HTTPExec
	_ = json.Unmarshal(execRaw, &spec)
	var address, cert string
	if spec.UseRecordingProxy {
		address, cert = s.Proxy.Snapshot()
	}
	body, err := tooldef.ExecuteHTTP(ctx, spec, params, address, cert)
	return customResult(tc, body, err)
}

// Agent runs and management tests share the same output cap.
func customResult(tc *actool.ToolContext, body string, err error) (actool.Result, error) {
	if err != nil {
		return actool.Errorf(err.Error()), nil
	}
	return actool.Text(actool.Capture(tc, body)), nil
}

func (s CustomRunner) run(ctx context.Context, kind, key string, execRaw json.RawMessage, params map[string]any, tc *actool.ToolContext) (actool.Result, error) {
	switch kind {
	case "command":
		return s.runCommandTool(ctx, execRaw, params, tc)
	case "script":
		return s.runScriptTool(ctx, key, execRaw, params, tc)
	case "http":
		return s.runHTTPTool(ctx, execRaw, params, tc)
	default:
		return actool.Errorf("未知自定义工具类型: " + kind), nil
	}
}

// Test uses the same dispatch and output capture as an agent call.
func (s CustomRunner) Test(ctx context.Context, in dto.ToolTestInput) dto.ToolTestResult {
	result, _ := s.run(ctx, in.Kind, "test", in.Exec, in.Params, &actool.ToolContext{WorkingDir: s.Dir})
	return dto.ToolTestResult{Output: result.Flatten(), IsError: result.IsError}
}
