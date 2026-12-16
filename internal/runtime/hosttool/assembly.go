package hosttool

import (
	"context"

	"github.com/Autumn-27/artex/agent"
	skillfiles "github.com/Autumn-27/artex/builder/file/skills"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/runtime/exploration"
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
	Runner   CustomRunner
}

// NewProvider binds the application resources before the scheduler is published.
func NewProvider(cfg *config.Config, r Resources) (*Provider, error) {
	records := db.NewFindingStore()
	tasks := Tasks{
		lookup:     func() (taskBinding, error) { return lookupTasks(cfg) },
		Options:    r.Options,
		Activities: db.NewActivityStore(), Profiles: db.NewLLMStore(),
	}
	if err := tasks.Bind(r.Engine); err != nil {
		return nil, err
	}
	return &Provider{
		traffic: Traffic{Queries: r.Runner.Proxy.Recorder},
		tasks:   tasks,
		findings: Findings{
			Registry: r.Registry, Records: records, Bindings: db.NewFindingTrafficBindingStore(),
			Options: r.Options, Evidence: r.Evidence,
		},
		retests: Retests{
			Registry: r.Registry, Records: records, Store: db.NewFindingRetestStore(),
			Constraints: db.NewTaskConstraintStore(),
		},
		skills:   Skills{Context: r.Context, Sync: r.Sync, Files: skillfiles.New(cfg)},
		platform: Platform{Catalog: db.NewToolStore(), MCP: db.NewMCPStore(), Assets: db.NewAssetStore()},
		runner:   r.Runner,
	}, nil
}
