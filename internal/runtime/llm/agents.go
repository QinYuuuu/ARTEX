package llm

import (
	"path/filepath"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/guard"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/transcript"
)

func (e Execution) newChat(p llm.Provider, cfg dto.ModelConfig) *agent.ChatAgent {
	tx := transcript.NewStore(filepath.Join(e.Dir, "transcripts"))
	chat := agent.NewChatAgent(p, cfg.Model, e.Dir, tx, cfg.CompactionWindow())
	chat.SetAgentOptions(e.Options)
	chat.SetProxy(e.Proxy.Snapshot())
	chat.SetWebSearch(agent.WebSearchOpts(e.Options.CurrentWebSearch()))
	chat.SetGuard(guard.NewWithInterceptor(e.Interceptor))
	chat.SetNonStreaming(func() bool { return !cfg.Stream })
	chat.SetMaxTokens(func() int { return cfg.MaxTokens })
	chat.SetNoaEnabled(e.Options.NoaCompactionEnabled)
	return chat
}

func (r *Runtime) binding(key string) *int64 {
	if key != "" && r.agents != nil {
		if a, _ := r.agents.GetAgentByKey(key); a != nil {
			return a.LLMProfileID
		}
	}
	return nil
}

// ChatAvailable reports whether a live chat agent can be resolved for key.
// Callers use it as a preflight; ResolveChat performs the same lookup again when
// the turn starts.
func (e Execution) ChatAvailable(key string) bool {
	if e.Runtime == nil {
		return false
	}
	return e.ResolveChat(key, nil) != nil
}

// ChatUnavailableReason explains why no ChatAgent could be resolved, so the user
// knows whether to add a config, activate one, or pick one for this conversation.
func (e Execution) ChatUnavailableReason() string {
	if e.Runtime != nil && e.Runtime.pg != nil {
		store := db.NewLLMStoreWithDB(e.Runtime.pg)
		if profiles, err := store.ListProfiles(); err == nil && len(profiles) == 0 {
			return "尚未配置 LLM：请到 系统 → LLM 配置 添加一个配置"
		}
		if active, err := store.ActiveProfile(); err == nil && active == nil {
			return "没有已激活的 LLM 配置：请到 系统 → LLM 配置 激活一个，或在本对话为该会话指定一个配置"
		}
	}
	return "LLM 未就绪，无法对话：请检查 系统 → LLM 配置是否有可用且已激活的配置"
}

// ResolveChat is shared by preflight and execution. A binding overrides the
// conversation pin. An unusable selection falls back to the global agent.
func (e Execution) ResolveChat(key string, pin *int64) *agent.ChatAgent {
	if bound := e.binding(key); bound != nil {
		pin = bound
	}
	if pin != nil {
		if chat := e.profileChat(*pin); chat != nil {
			return chat
		}
	}
	return e.snapshot().chat
}

// Tie the chat agent to the provider entry itself. Construction may query
// stores, so do it unlocked and retry if invalidation replaced the entry.
func (e Execution) profileChat(id int64) *agent.ChatAgent {
	for {
		entry := e.profileEntry(id)
		if entry == nil {
			return nil
		}
		e.provCacheMu.Lock()
		chat := entry.chat
		e.provCacheMu.Unlock()
		if chat != nil {
			return chat
		}
		chat = e.newChat(e.PoolForBinding(id, entry.prov, entry.cfg), entry.cfg)
		e.provCacheMu.Lock()
		if e.provByProfile[id] != entry {
			e.provCacheMu.Unlock()
			continue
		}
		if entry.chat == nil {
			entry.chat = chat
		}
		chat = entry.chat
		e.provCacheMu.Unlock()
		return chat
	}
}

func (r *Runtime) AgentBindingProvider(key string) (llm.Provider, dto.ModelConfig, bool) {
	if id := r.binding(key); id != nil {
		if p, cfg, ok := r.ProviderForProfile(*id); ok {
			return r.PoolForBinding(*id, p, cfg), cfg, true
		}
	}
	return nil, dto.ModelConfig{}, false
}

// An exhausted explicit chain is a hard stop for unbound roles.
func (r *Runtime) TaskAvailable(state taskruntime.LLMState, roles ...string) bool {
	if len(roles) == 0 {
		return false
	}
	unboundReady := r.Ready()
	if len(state.ProfileIDs) > 0 {
		unboundReady = state.ActiveID != nil && r.ProfileAvailable(*state.ActiveID)
	}
	for _, key := range roles {
		if _, _, ok := r.AgentBindingProvider(key); !ok && !unboundReady {
			return false
		}
	}
	return true
}

func (r *Runtime) EvictTask(id string) {
	r.taskMu.Lock()
	delete(r.tasks, id)
	r.taskMu.Unlock()
}

func (r *Runtime) invalidateTasks() {
	r.taskMu.Lock()
	r.tasks = nil
	r.taskMu.Unlock()
}

// InvalidateProfiles drops providers and their chat agents as one generation,
// then discards task agents. Existing turns may finish on their old references.
func (r *Runtime) InvalidateProfiles() {
	r.reloadMu.Lock()
	defer r.reloadMu.Unlock()
	r.provCacheMu.Lock()
	r.provCacheGen++
	r.provByProfile = make(map[int64]*provEntry)
	r.provCacheMu.Unlock()
	r.invalidateTasks()
}
