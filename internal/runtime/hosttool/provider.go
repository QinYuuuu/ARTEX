package hosttool

import (
	"context"
	"log"

	"github.com/Autumn-27/artex/builder/file/skills"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/traffic"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	actool "github.com/Autumn-27/norma/tool"
)

// Resources borrows the running application's task handles and services.
// Context is the application lifetime used for skill synchronization.
type Resources struct {
	Context  context.Context
	Registry *taskruntime.Registry
	Engine   taskruntime.EngineReader
	Options  component.AgentOptions
	Evidence component.FindingEvidence
	Sync     component.SkillSync
	Runner   CustomRunner
}

// Provider creates fresh tools for each run without owning the shared resources.
type Provider struct {
	traffic  Traffic
	tasks    Tasks
	findings Findings
	retests  Retests
	skills   Skills
	platform Platform
	runner   CustomRunner
}

func New(cfg *config.Config, r Resources) (*Provider, error) {
	var service component.Traffic
	if r.Runner.Proxy.Recorder != nil {
		var err error
		service, err = traffic.New(cfg)
		if err != nil {
			return nil, err
		}
	}
	records := db.NewFindingStore()
	return &Provider{
		traffic: Traffic{Service: service},
		tasks: Tasks{
			Registry: r.Registry, Engine: r.Engine, Actions: taskToolActions{registry: r.Registry, cfg: cfg}, Options: r.Options,
			Activities: db.NewActivityStore(), Profiles: db.NewLLMStore(),
		},
		findings: Findings{
			Registry: r.Registry, Records: records, Bindings: db.NewFindingTrafficBindingStore(),
			Options: r.Options, Evidence: r.Evidence,
		},
		retests: Retests{
			Registry: r.Registry, Records: records, Store: db.NewFindingRetestStore(),
			Constraints: db.NewTaskConstraintStore(),
		},
		skills:   Skills{Context: r.Context, Sync: r.Sync, Files: skills.New(cfg)},
		platform: Platform{Catalog: db.NewToolStore(), MCP: db.NewMCPStore(), Assets: db.NewAssetStore()},
		runner:   r.Runner,
	}, nil
}

// Tools reads the live capture setting and custom definitions on every run.
func (p *Provider) Tools() ([]actool.CoreTool, map[string][]string) {
	var tools []actool.CoreTool
	proxy := p.runner.Proxy
	if p.traffic.Service != nil && proxy.Settings.RuntimeSnapshot().TrafficCapture {
		tools = p.traffic.Tools()
	}
	tools = append(tools, p.tasks.Tools()...)
	tools = append(tools, p.findings.Tools()...)
	tools = append(tools, p.retests.Tools()...)
	tools = append(tools, p.skills.Tools()...)
	tools = append(tools, p.platform.Tools()...)
	custom, deferred, err := p.runner.Tools(p.platform.Catalog)
	if err != nil {
		log.Printf("[custom-tool] 加载失败: %v", err)
		return tools, nil
	}
	return append(tools, custom...), deferred
}
