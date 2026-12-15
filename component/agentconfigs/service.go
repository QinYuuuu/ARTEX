// Package agentconfigs owns Agent configuration and prompt management use cases.
package agentconfigs

import (
	"context"
	"log"
	"regexp"
	"strings"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
)

type agentRuntime interface {
	InvalidateProfiles()
	RefreshAgents()
}

type service struct {
	store      db.AgentStore
	visibility db.VisibilityStore
	profiles   db.LLMStore
	triggers   db.TriggerStore
	runtime    agentRuntime
}

var _ component.AgentConfigs = (*service)(nil)
var reAgentKey = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func New(cfg *config.Config) (component.AgentConfigs, error) {
	runtime, err := llmruntime.LookupExecution(cfg)
	if err != nil {
		return nil, err
	}
	return &service{
		store:      db.NewAgentStore(),
		visibility: db.NewVisibilityStore(),
		profiles:   db.NewLLMStore(),
		triggers:   db.NewTriggerStore(),
		runtime:    runtime,
	}, nil
}

func (s *service) Ready(context.Context) error {
	if s.store == nil {
		return apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
	}
	return nil
}

func (s *service) find(ctx context.Context, key string) (*db.Agent, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	a, err := s.store.GetAgentByKey(key)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, apperrors.New(apperrors.NotFound, "agent not found")
	}
	return a, nil
}

func (s *service) Prepare(ctx context.Context, key, action string) (dto.AgentTarget, error) {
	a, err := s.find(ctx, key)
	if err != nil {
		return dto.AgentTarget{}, err
	}
	out := dto.AgentTarget{ID: a.ID, Key: a.Key, Builtin: a.Builtin, TriggerRunMode: a.TriggerRunMode,
		TriggerMergeMode: a.TriggerMergeMode, TriggerMaxParallel: a.TriggerMaxParallel, TaskTimeoutWrapupMaxTurns: a.TaskTimeoutWrapupMaxTurns}
	return out, authorize(out, action)
}

func authorize(a dto.AgentTarget, action string) error {
	if !a.Builtin {
		return nil
	}
	var message string
	switch action {
	case "update":
		message = "内置 agent 不可修改名称/描述"
	case "delete":
		message = "内置 agent 不可删除"
	case "create_trigger":
		message = "触发器仅支持自定义 agent"
	}
	if message != "" {
		return apperrors.New(apperrors.Invalid, message)
	}
	return nil
}

func (s *service) List(ctx context.Context) ([]dto.Agent, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	agents, err := s.store.ListAgents()
	if err != nil {
		return nil, err
	}
	out := agentDTOs(agents)
	if mcp, skill, tools, err := s.store.AgentBindingCounts(); err == nil {
		for i := range out {
			out[i].McpCount = mcp[agents[i].ID]
			out[i].SkillCount = skill[agents[i].ID]
			out[i].ToolCount = tools[agents[i].Key]
		}
	}
	return out, nil
}

func (s *service) Create(ctx context.Context, in dto.AgentCreate) (dto.Agent, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.Agent{}, err
	}
	in.Key, in.Name = strings.TrimSpace(in.Key), strings.TrimSpace(in.Name)
	if !reAgentKey.MatchString(in.Key) {
		return dto.Agent{}, apperrors.New(apperrors.Invalid, "key 需小写字母开头，仅含小写字母/数字/下划线")
	}
	if in.Name == "" {
		return dto.Agent{}, apperrors.New(apperrors.Invalid, "名称不能为空")
	}
	if exist, _ := s.store.GetAgentByKey(in.Key); exist != nil {
		return dto.Agent{}, apperrors.New(apperrors.Conflict, "该 key 已存在")
	}
	a, err := s.store.CreateAgent(in.Key, in.Name, in.Description)
	if err != nil {
		return dto.Agent{}, err
	}
	if err := s.store.SeedPromptIfEmpty(a.ID, agent.DefaultAssistantPrompt); err != nil {
		log.Printf("[agents] seed starter prompt for %s 失败: %v", a.Key, err)
	}
	return agentDTO(a), nil
}

func (s *service) Update(ctx context.Context, a dto.AgentTarget, in dto.AgentMeta) error {
	if err := authorize(a, "update"); err != nil {
		return err
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return apperrors.New(apperrors.Invalid, "名称不能为空")
	}
	return s.store.UpdateAgentMeta(a.Key, in.Name, in.Description)
}

func (s *service) Delete(ctx context.Context, a dto.AgentTarget) error {
	if err := authorize(a, "delete"); err != nil {
		return err
	}
	if err := s.store.DeleteAgent(a.Key); err != nil {
		return err
	}
	if err := s.store.RemoveAgentFromToolBindings(a.Key); err != nil {
		log.Printf("[agents] 清理 %s 工具绑定失败: %v", a.Key, err)
	}
	if err := s.triggers.DeleteTriggersForAgent(a.Key); err != nil {
		log.Printf("[agents] 清理 %s 触发器失败: %v", a.Key, err)
	}
	return nil
}

func (s *service) Get(ctx context.Context, key string) (dto.AgentDetail, error) {
	a, err := s.find(ctx, key)
	if err != nil {
		return dto.AgentDetail{}, err
	}
	cur, _ := s.store.CurrentPrompt(a.ID)
	vars, _ := s.store.PromptVars(a.ID)
	vers, _ := s.store.ListPromptVersions(a.ID)
	if vers == nil {
		vers = []db.PromptVersion{}
	}
	mcp, _ := s.visibility.AgentVisible(ctx, a.ID, "mcp")
	skills, _ := s.visibility.AgentSkillNames(ctx, a.ID)
	if skills == nil {
		skills = []string{}
	}
	profiles, _ := s.profiles.ListProfiles()
	choices := make([]dto.AgentProfileChoice, 0, len(profiles))
	for _, p := range profiles {
		choices = append(choices, dto.AgentProfileChoice{ID: p.ID, Name: p.Name, Model: p.Model, IsDefault: p.IsDefault})
	}
	return dto.AgentDetail{Agent: agentDTO(a), Prompt: cur, Variables: promptVarsDTO(withGlobalVars(vars)), Versions: promptVersionsDTO(vers),
		Visibility: dto.AgentVisibility{MCP: mcp, Skill: skills}, LLMProfiles: choices,
		WrapupPrompt: a.WrapupPrompt, WrapupDefault: agent.WrapupDefault(a.Key), WrapupMaxTurns: a.WrapupMaxTurns, WrapupMaxTurnsDefault: agent.WrapupTurnsDefault(a.Key),
		TaskTimeoutWrapupSupported: agent.TaskTimeoutWrapupDefault(a.Key) != "", TaskTimeoutWrapupPrompt: a.TaskTimeoutWrapupPrompt,
		TaskTimeoutWrapupDefault: agent.TaskTimeoutWrapupDefault(a.Key), TaskTimeoutWrapupMaxTurns: a.TaskTimeoutWrapupMaxTurns, TaskTimeoutWrapupMaxTurnsDefault: agent.WrapupTurnsDefault(a.Key)}, nil
}
