package tasks

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component/internal/llmprofile"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

type profileProvider interface {
	ProfileAvailable(int64) bool
}

type llmEnvironment interface {
	Current() (dto.LLMConfig, bool)
	CurrentProfileName() string
}

// Validate in chain order so the first invalid entry determines the error.
func (s *service) validateProfiles(ids []int64) error {
	seen := make(map[int64]bool, len(ids))
	for _, id := range ids {
		if id <= 0 || seen[id] {
			return apperrors.New(apperrors.Invalid, "LLM 配置 id 无效或重复")
		}
		seen[id] = true
		if !llmprofile.Ready(s.profiles, id) {
			return apperrors.New(apperrors.Invalid, fmt.Sprintf("LLM 配置 #%d 不存在或未设置 API Key", id))
		}
	}
	return nil
}

// UpdateLLM validates the profile IDs, commits the new chain and then
// publishes it, reopens quota-blocked intents and emits the switch activity.
func (s *service) UpdateLLM(ctx context.Context, id string, patch dto.TaskLLMPatch) (dto.TaskLLMUpdateResult, error) {
	if err := s.CheckExists(ctx, id); err != nil {
		return dto.TaskLLMUpdateResult{}, err
	}
	if err := s.validateProfiles(patch.LLMProfileIDs); err != nil {
		return dto.TaskLLMUpdateResult{}, err
	}
	active := int64(0)
	if patch.ActiveLLMProfileID != nil {
		active = *patch.ActiveLLMProfileID
	}
	out, err := s.replaceLLM(id, patch.LLMProfileIDs, active)
	if err != nil {
		return dto.TaskLLMUpdateResult{}, apperrors.New(apperrors.Invalid, err.Error())
	}
	return out, nil
}

func (s *service) replaceLLM(id string, ids []int64, active int64) (dto.TaskLLMUpdateResult, error) {
	numeric, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return dto.TaskLLMUpdateResult{}, err
	}
	before, _ := s.registry.TaskLLMState(id)
	if err := s.tasks.ReplaceTaskLLMProfiles(numeric, ids, active); err != nil {
		return dto.TaskLLMUpdateResult{}, err
	}
	row, err := s.tasks.GetTask(numeric)
	if err != nil {
		return dto.TaskLLMUpdateResult{}, err
	}
	reopened := int64(0)
	if row != nil {
		s.registry.CommitTaskLLMState(id, taskruntime.LLMState{
			ProfileID:      row.LLMProfileID,
			ProfileIDs:     row.LLMProfileIDs,
			ActiveID:       row.ActiveLLMProfileID,
			ChainRevision:  row.LLMChainRevision,
			FailoverState:  row.LLMFailoverState,
			FailoverReason: row.LLMFailoverReason,
		})
		// Terminal tasks keep their chain editable but do not reopen blocked
		// intents: no worker is running, so reopening would create dead state.
		if !db.IsTerminal(row.Status) {
			reopened, err = s.reopenQuotaBlockedIntents(id)
			if err != nil {
				return dto.TaskLLMUpdateResult{}, err
			}
		}
	}
	// Profile edits affect only subsequent LLM calls. Existing in-flight calls
	// retain their provider; reconciling lets an idle task resume promptly.
	s.registry.Notify(id)
	s.registry.Reconcile()
	after, _ := s.registry.TaskLLMState(id)
	out := dto.TaskLLMUpdateResult{
		ID:                 id,
		LLMProfileIDs:      after.ProfileIDs,
		ActiveLLMProfileID: after.ActiveID,
		LLMFailoverState:   after.FailoverState,
		ReopenedIntents:    reopened,
	}
	if !sameOptionalID(before.ActiveID, after.ActiveID) {
		event, emitErr := s.emitLLMSwitch(id, before.ActiveID, after.ActiveID)
		if emitErr == nil {
			out.SwitchEvent = &event
		}
	}
	return out, nil
}

func (s *service) reopenQuotaBlockedIntents(id string) (int64, error) {
	expID, ok := s.registry.ExplorationID(id)
	if !ok {
		return 0, nil
	}
	store, err := s.explorationStore(expID)
	if err != nil {
		return 0, err
	}
	return store.ReopenIntentsByBlockedReason(db.IntentBlockedLLMQuota)
}

type llmAuditProfile struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Format string `json:"format"`
	Model  string `json:"model"`
}

type llmTransitionAudit struct {
	Mode     string           `json:"mode"`
	Reason   string           `json:"reason"`
	Previous *llmAuditProfile `json:"previous,omitempty"`
	Next     *llmAuditProfile `json:"next,omitempty"`
}

type llmActivityMetadata struct {
	LLMTransition llmTransitionAudit `json:"llm_transition"`
}

func (s *service) emitLLMSwitch(id string, previousID, nextID *int64) (dto.Activity, error) {
	previous := s.auditProfile(previousID)
	next := s.auditProfile(nextID)
	summary := fmt.Sprintf("用户手动将任务 LLM 从 %s 切换到 %s", llmAuditProfileLabel(previous), llmAuditProfileLabel(next))
	metadata, _ := json.Marshal(llmActivityMetadata{LLMTransition: llmTransitionAudit{
		Mode: "manual", Reason: "用户手动切换任务 LLM", Previous: previous, Next: next,
	}})
	return s.registry.EmitActivity(id, taskruntime.Activity{
		Worker: "system", Kind: "llm_switch", Summary: summary, Detail: summary, Metadata: metadata,
	})
}

func (s *service) auditProfile(id *int64) *llmAuditProfile {
	if id == nil || *id <= 0 {
		return nil
	}
	p, err := s.profiles.ProfileByID(*id)
	if err != nil || p == nil {
		return &llmAuditProfile{ID: *id, Name: fmt.Sprintf("配置 #%d", *id)}
	}
	return &llmAuditProfile{ID: p.ID, Name: p.Name, Format: p.Format, Model: p.Model}
}

func llmAuditProfileLabel(profile *llmAuditProfile) string {
	if profile == nil {
		return "默认配置"
	}
	name := profile.Name
	if name == "" {
		name = fmt.Sprintf("配置 #%d", profile.ID)
	}
	detail := make([]string, 0, 2)
	if profile.Format != "" {
		detail = append(detail, profile.Format)
	}
	if profile.Model != "" {
		detail = append(detail, profile.Model)
	}
	if len(detail) == 0 {
		return name
	}
	return fmt.Sprintf("%s（%s）", name, strings.Join(detail, " / "))
}

func sameOptionalID(a, b *int64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// LLMResolution reports the provider resolved for each task role:
// role Agent binding -> explicit task chain -> active/global environment config.
func (s *service) LLMResolution(ctx context.Context, id string) (dto.TaskLLMRoles, error) {
	if err := s.CheckExists(ctx, id); err != nil {
		return dto.TaskLLMRoles{}, err
	}
	state, ok := s.registry.TaskLLMState(id)
	if !ok {
		return dto.TaskLLMRoles{}, apperrors.New(apperrors.NotFound, "task not found")
	}
	var out dto.TaskLLMRoles
	for _, role := range []struct {
		agentKey string
		assign   func(dto.TaskLLMResolution)
	}{
		{"mainagent", func(v dto.TaskLLMResolution) { out.MainAgent = v }},
		{"planner", func(v dto.TaskLLMResolution) { out.Planner = v }},
		{"worker", func(v dto.TaskLLMResolution) { out.Worker = v }},
	} {
		resolved, err := s.resolveTaskRoleLLM(state, role.agentKey)
		if err != nil {
			return dto.TaskLLMRoles{}, err
		}
		role.assign(resolved)
	}
	return out, nil
}

func (s *service) resolveTaskRoleLLM(state taskruntime.LLMState, agentKey string) (dto.TaskLLMResolution, error) {
	a, err := s.agents.GetAgentByKey(agentKey)
	if err != nil {
		return dto.TaskLLMResolution{}, fmt.Errorf("load agent %q: %w", agentKey, err)
	}
	if a != nil && a.LLMProfileID != nil {
		p, err := s.profiles.ProfileByID(*a.LLMProfileID)
		if err != nil {
			return dto.TaskLLMResolution{}, fmt.Errorf("load agent LLM profile: %w", err)
		}
		if p != nil {
			resolved := s.resolutionFromProfile(p, "agent_binding")
			if resolved.Available {
				return resolved, nil
			}
		}
	}
	if len(state.ProfileIDs) > 0 {
		if state.ActiveID == nil {
			return dto.TaskLLMResolution{Source: "task_chain", Reason: "任务 LLM 配置链额度已耗尽"}, nil
		}
		p, err := s.profiles.ProfileByID(*state.ActiveID)
		if err != nil {
			return dto.TaskLLMResolution{}, fmt.Errorf("load task LLM profile: %w", err)
		}
		return s.resolutionFromProfile(p, "task_chain"), nil
	}
	p, err := s.profiles.ActiveProfile()
	if err != nil {
		return dto.TaskLLMResolution{}, fmt.Errorf("load global LLM profile: %w", err)
	}
	if p != nil {
		resolved := s.resolutionFromProfile(p, "global_profile")
		if resolved.Available {
			return resolved, nil
		}
	}
	if s.llmEnv == nil {
		return dto.TaskLLMResolution{Source: "global", Reason: "没有可用的 LLM 配置"}, nil
	}
	cfg, on := s.llmEnv.Current()
	if on {
		name := s.llmEnv.CurrentProfileName()
		if name == "" {
			name = "全局配置"
		}
		return dto.TaskLLMResolution{
			Name: name, Format: cfg.Provider, Model: cfg.Model,
			Source: "environment", Available: true,
		}, nil
	}
	return dto.TaskLLMResolution{Source: "global", Reason: "没有可用的 LLM 配置"}, nil
}

func (s *service) resolutionFromProfile(p *db.LLMProfile, source string) dto.TaskLLMResolution {
	if p == nil {
		return dto.TaskLLMResolution{Source: source, Reason: "LLM 配置不存在"}
	}
	id := p.ID
	result := dto.TaskLLMResolution{
		ProfileID: &id,
		Name:      p.Name,
		Format:    p.Format,
		Model:     p.Model,
		Source:    source,
	}
	if p.APIKey == "" {
		result.Reason = "LLM 配置未设置 API Key"
		return result
	}
	if s.providers == nil {
		result.Reason = "LLM 配置格式或参数无效"
		return result
	}
	if !s.providers.ProfileAvailable(p.ID) {
		result.Reason = "LLM 配置格式或参数无效"
		return result
	}
	result.Available = true
	return result
}
