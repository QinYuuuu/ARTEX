package settings

import (
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
)

// AgentOptions borrows the application settings state. Role configuration and
// prompt versions are read from the stores when each run needs them.
type AgentOptions struct {
	state    State
	settings db.SettingsStore
	profiles db.LLMStore
	agents   db.AgentStore
}

// NewAgentOptions can be called before model execution is registered.
func NewAgentOptions(cfg *config.Config) (*AgentOptions, error) {
	state, err := Lookup(cfg)
	if err != nil {
		return nil, err
	}
	return &AgentOptions{
		state: state, settings: db.NewSettingsStore(),
		profiles: db.NewLLMStore(), agents: db.NewAgentStore(),
	}, nil
}

func (o *AgentOptions) RoleOptions(key string) dto.AgentRunOptions {
	// A missing row uses the original worker timeout. An explicit zero is unlimited.
	out := dto.AgentRunOptions{RunSeconds: 1200, WebSearch: o.CurrentWebSearch()}
	if o.agents != nil {
		if row, err := o.agents.GetAgentByKey(key); err == nil && row != nil {
			out.MaxTurns, out.RunSeconds = row.MaxTurns, row.RunSecs
			out.WebSearch.Enabled = out.WebSearch.Enabled && row.WebSearch
			return out
		}
	}
	out.WebSearch.Enabled = false
	return out
}

// RunPrompts reads the role once per run. A missing or unreadable template
// leaves the independently stored wrap-up options intact.
func (o *AgentOptions) RunPrompts(key string) dto.AgentPrompts {
	if o.agents == nil {
		return dto.AgentPrompts{}
	}
	row, err := o.agents.GetAgentByKey(key)
	if err != nil || row == nil {
		return dto.AgentPrompts{}
	}
	out := dto.AgentPrompts{
		WrapupPrompt: row.WrapupPrompt, WrapupMaxTurns: row.WrapupMaxTurns,
		TaskTimeoutWrapupPrompt:   row.TaskTimeoutWrapupPrompt,
		TaskTimeoutWrapupMaxTurns: row.TaskTimeoutWrapupMaxTurns,
	}
	if tmpl, err := o.agents.CurrentPrompt(row.ID); err == nil {
		out.System = tmpl
	}
	return out
}

func (o *AgentOptions) CurrentWebSearch() dto.WebSearchOptions {
	var snapshot dto.WebSearchState
	if o.state != nil {
		snapshot = o.state.Snapshot()
	}
	return WebSearchOptions(o.profiles, snapshot)
}

func (o *AgentOptions) InjectPlannerConstraints() bool { return InjectPlannerConstraints(o.settings) }

func (o *AgentOptions) InjectWorkerConstraints() bool { return InjectWorkerConstraints(o.settings) }

func (o *AgentOptions) FindingTrafficBindingEnabled() bool {
	return FindingTrafficBindingEnabled(o.settings)
}

func (o *AgentOptions) NoaCompactionEnabled() bool { return NoaCompactionEnabled(o.settings) }
