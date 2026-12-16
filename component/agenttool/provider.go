package agenttool

import (
	"context"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/skill"
	"github.com/Autumn-27/artex/component/traffic"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/runtime/hosttool"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

// Resources borrows the running application's public runtime interfaces.
// Context is the application lifetime used for skill synchronization.
type Resources struct {
	Context  context.Context
	Registry taskruntime.Registry
	Engine   taskruntime.Engine
	Options  agent.AgentOptions
	Evidence component.FindingEvidence
	Sync     component.SkillSync
	Runner   hosttool.CustomRunner
}

func newHostProvider(cfg *config.Config, r Resources) (*hosttool.Provider, error) {
	var service component.Traffic
	if r.Runner.Proxy.Recorder != nil {
		var err error
		service, err = traffic.New(cfg)
		if err != nil {
			return nil, err
		}
	}
	skills, err := skill.New(cfg)
	if err != nil {
		return nil, err
	}
	records := db.NewFindingStore()
	tasks := hosttool.Tasks{
		Actions: taskToolActions{cfg: cfg}, Options: r.Options,
		Activities: db.NewActivityStore(), Profiles: db.NewLLMStore(),
	}
	if err := tasks.Bind(r.Engine); err != nil {
		return nil, err
	}
	return &hosttool.Provider{
		Traffic: hosttool.Traffic{Service: service},
		Tasks:   tasks,
		Findings: hosttool.Findings{
			Registry: r.Registry, Records: records, Bindings: db.NewFindingTrafficBindingStore(),
			Options: r.Options, Evidence: r.Evidence,
		},
		Retests: hosttool.Retests{
			Registry: r.Registry, Records: records, Store: db.NewFindingRetestStore(),
			Constraints: db.NewTaskConstraintStore(),
		},
		Skills:   hosttool.Skills{Context: r.Context, Sync: r.Sync, Service: skills},
		Platform: hosttool.Platform{Catalog: db.NewToolStore(), MCP: db.NewMCPStore(), Assets: db.NewAssetStore()},
		Runner:   r.Runner,
	}, nil
}
