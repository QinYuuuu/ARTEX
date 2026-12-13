// Package agentoptions reads settings and prompts for Agent execution.
package agentoptions

import (
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/settings"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
)

type runOptions struct {
	*settings.Reader
	store db.AgentStore
}

// New can be called before model execution is registered.
func New(cfg *config.Config) (component.AgentOptions, error) {
	reader, err := settings.NewReader(cfg)
	if err != nil {
		return nil, err
	}
	return &runOptions{Reader: reader, store: db.NewAgentStore()}, nil
}

func (o *runOptions) RoleOptions(key string) dto.AgentRunOptions {
	// A missing row uses the original worker timeout. An explicit zero is unlimited.
	out := dto.AgentRunOptions{RunSeconds: 1200, WebSearch: o.CurrentWebSearch()}
	if o.store != nil {
		if row, err := o.store.GetAgentByKey(key); err == nil && row != nil {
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
func (o *runOptions) RunPrompts(key string) dto.AgentPrompts {
	if o.store == nil {
		return dto.AgentPrompts{}
	}
	row, err := o.store.GetAgentByKey(key)
	if err != nil || row == nil {
		return dto.AgentPrompts{}
	}
	out := dto.AgentPrompts{
		WrapupPrompt: row.WrapupPrompt, WrapupMaxTurns: row.WrapupMaxTurns,
		TaskTimeoutWrapupPrompt:   row.TaskTimeoutWrapupPrompt,
		TaskTimeoutWrapupMaxTurns: row.TaskTimeoutWrapupMaxTurns,
	}
	if tmpl, err := o.store.CurrentPrompt(row.ID); err == nil {
		out.System = tmpl
	}
	return out
}
