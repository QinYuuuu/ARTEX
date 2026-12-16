package agenttool

import (
	"context"

	"github.com/Autumn-27/artex/agent"
	skillfiles "github.com/Autumn-27/artex/builder/file/skills"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/runtime/exploration"
	"github.com/Autumn-27/artex/internal/runtime/hosttool"
	"github.com/Autumn-27/artex/internal/runtime/skillsync"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

// Resources borrows the running application's public runtime interfaces.
// Context is the application lifetime used for skill synchronization.
type Resources struct {
	Context  context.Context
	Registry taskruntime.Registry
	Engine   taskruntime.Engine
	Options  agent.AgentOptions
	Evidence exploration.Evidence
	Sync     skillsync.Git
	Runner   hosttool.CustomRunner
}

func newHostProvider(cfg *config.Config, r Resources) (*hosttool.Provider, error) {
	records := db.NewFindingStore()
	tasks := hosttool.Tasks{
		Actions: taskToolActions{cfg: cfg}, Options: r.Options,
		Activities: db.NewActivityStore(), Profiles: db.NewLLMStore(),
	}
	if err := tasks.Bind(r.Engine); err != nil {
		return nil, err
	}
	return &hosttool.Provider{
		Traffic: hosttool.Traffic{Queries: r.Runner.Proxy.Recorder},
		Tasks:   tasks,
		Findings: hosttool.Findings{
			Registry: r.Registry, Records: records, Bindings: db.NewFindingTrafficBindingStore(),
			Options: r.Options, Evidence: r.Evidence,
		},
		Retests: hosttool.Retests{
			Registry: r.Registry, Records: records, Store: db.NewFindingRetestStore(),
			Constraints: db.NewTaskConstraintStore(),
		},
		Skills:   hosttool.Skills{Context: r.Context, Sync: r.Sync, Files: skillfiles.New(cfg)},
		Platform: hosttool.Platform{Catalog: db.NewToolStore(), MCP: db.NewMCPStore(), Assets: db.NewAssetStore()},
		Runner:   r.Runner,
	}, nil
}
