package task

import (
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/runtime/internal/taskstate"
	"github.com/Autumn-27/norma/llm"
)

// Each cached role resolves the current provider afresh for every model call.
// The selection retains only the task handle and revision for that call.
type taskRouter struct {
	models           Models
	store            db.TaskStore
	profiles         db.LLMStore
	registry         *taskstate.Index
	emit             func(taskstate.Handle, Activity) dto.ActivityEvent
	taskID, agentKey string
}

func (e *agentCache) router(id, role string) *taskRouter {
	return &taskRouter{
		models: e.models, store: e.store, profiles: e.profiles,
		registry: e.resources.Runs.Index, emit: e.resources.emitActivity,
		taskID: id, agentKey: role,
	}
}

type taskLLMSelection struct {
	task      taskstate.Handle
	profileID int64
	revision  int64
	provider  llm.Provider
	// retry 是这次选中的配置解析出来的重试参数(profile 覆盖 → 全局策略 → 内置默认)。
	// 同 provider 安全窗口重试按它走,所以换了 profile 就换一套重试节奏。
	retry dto.ModelRetryConfig
}

// current resolves the provider this role runs on, by precedence:
// Agent 绑定 → 任务 LLM 配置链 → 全局/环境配置。
// 绑定优先于任务链：某个角色被显式指定了模型，就一直跑在那个模型上；绑定不存在或
// 构建失败时才降级到任务链，任务链为空时再降级到全局配置。
// 返回的 profile id 只有走任务链时才非零 —— streamTaskLLM 以此判断额度错误是否
// 应该推进任务的故障转移状态（绑定/全局路径不改任务链状态，沿用既有语义）。
func (r *taskRouter) current() (taskLLMSelection, error) {
	taskNum, err := parseTaskID(r.taskID)
	if err != nil {
		return taskLLMSelection{}, err
	}
	pt, err := r.store.GetTask(taskNum)
	if err != nil {
		return taskLLMSelection{}, err
	}
	if pt == nil {
		return taskLLMSelection{}, fmt.Errorf("task %s not found", r.taskID)
	}
	r.syncTaskLLMState(pt)
	t := r.registry.Resolve(r.taskID)
	sel := taskLLMSelection{task: t, revision: pt.LLMChainRevision}
	if prov, cfg, ok := r.models.AgentBindingProvider(r.agentKey); ok {
		sel.provider, sel.retry = prov, cfg.Retry
		return sel, nil
	}
	if len(pt.LLMProfileIDs) > 0 {
		if pt.ActiveLLMProfileID == nil {
			return sel, &apperrors.TaskLLMError{TaskID: r.taskID, ChainExhausted: true, Cause: errors.New("all selected profiles are quota exhausted")}
		}
		sel.profileID = *pt.ActiveLLMProfileID
		prov, cfg, ok := r.models.ProviderForProfile(sel.profileID)
		if !ok {
			return sel, fmt.Errorf("LLM profile #%d is missing or invalid", sel.profileID)
		}
		sel.provider, sel.retry = prov, cfg.Retry
		return sel, nil
	}
	prov, cfg, ok := r.models.GlobalProvider()
	if !ok {
		return sel, fmt.Errorf("task %s has no available fallback LLM provider", r.taskID)
	}
	sel.provider, sel.retry = prov, cfg.Retry
	return sel, nil
}

// activeCfg resolves the task's currently-active LLM config, mirroring current()'s
// source precedence (agent binding → active chain profile → global). Read-only and
// best-effort: ok=false when nothing resolves, leaving the per-setting fallback to
// the caller. If failover switches profiles, the change takes effect on the next
// agent run (a fresh Session is built per run in captureRun).
func (r *taskRouter) activeCfg() (dto.ModelConfig, bool) {
	taskNum, err := parseTaskID(r.taskID)
	if err != nil {
		return dto.ModelConfig{}, false
	}
	pt, err := r.store.GetTask(taskNum)
	if err != nil || pt == nil {
		return dto.ModelConfig{}, false
	}
	if _, cfg, ok := r.models.AgentBindingProvider(r.agentKey); ok {
		return cfg, true
	}
	if len(pt.LLMProfileIDs) > 0 && pt.ActiveLLMProfileID != nil {
		if _, cfg, ok := r.models.ProviderForProfile(*pt.ActiveLLMProfileID); ok {
			return cfg, true
		}
	}
	if _, cfg, ok := r.models.GlobalProvider(); ok {
		return cfg, true
	}
	return dto.ModelConfig{}, false
}

// NonStreaming reports whether the task's currently-active LLM source is set to
// non-streaming. Unresolvable → streaming (false), the safe default.
func (r *taskRouter) NonStreaming() bool {
	cfg, ok := r.activeCfg()
	return ok && !cfg.Stream
}

// MaxTokens returns the currently-active source's per-reply output cap.
// Unresolvable → 0, i.e. send no cap, matching the pre-setting behaviour.
func (r *taskRouter) MaxTokens() int {
	cfg, _ := r.activeCfg() // 未解析出配置时是零值 0
	return cfg.MaxTokens
}

func parseTaskID(id string) (int64, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("invalid task id %q", id)
	}
	return n, nil
}

// CompactionWindow uses the role binding first. An explicit chain uses the
// smallest configured window so a later switch can still fit the transcript.
func (r *taskRouter) CompactionWindow() int {
	if _, cfg, ok := r.models.AgentBindingProvider(r.agentKey); ok {
		return cfg.CompactionWindow()
	}
	taskNum, err := parseTaskID(r.taskID)
	if err != nil {
		return (dto.ModelConfig{}).CompactionWindow()
	}
	chain, err := r.store.TaskLLMProfiles(taskNum)
	if err != nil {
		return (dto.ModelConfig{}).CompactionWindow()
	}
	if len(chain) == 0 {
		if _, cfg, ok := r.models.GlobalProvider(); ok {
			return cfg.CompactionWindow()
		}
		return (dto.ModelConfig{}).CompactionWindow()
	}
	minimum := 0
	for _, entry := range chain {
		if cfg, ok := r.models.LoadProfileConfig(entry.ProfileID); ok {
			window := cfg.CompactionWindow()
			if minimum == 0 || window < minimum {
				minimum = window
			}
		}
	}
	if minimum == 0 {
		return (dto.ModelConfig{}).CompactionWindow()
	}
	return minimum
}

// ModelState maps the committed row for manual edits, deletion recovery and
// automatic failover. The task handle copies the IDs when accepting a revision.
func ModelState(row *db.Task) LLMState {
	return LLMState{
		ProfileID: cloneID(row.LLMProfileID), ActiveID: cloneID(row.ActiveLLMProfileID),
		ProfileIDs: slices.Clone(row.LLMProfileIDs), ChainRevision: row.LLMChainRevision,
		FailoverState: row.LLMFailoverState, FailoverReason: row.LLMFailoverReason,
	}
}

func (r *taskRouter) syncTaskLLMState(pt *db.Task) {
	r.registry.CommitTaskLLMState(strconv.FormatInt(pt.ID, 10), ModelState(pt))
}
