package server

import (
	"log"

	"github.com/Autumn-27/artex/builder/file/skills"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/runtime/hosttool"
	actool "github.com/Autumn-27/norma/tool"
)

func (r *Runtime) skillRoot() string {
	if r.skillSync != nil {
		return r.skillSync.Root()
	}
	return r.skillDir
}

func (r *Runtime) customToolRunner() hosttool.CustomRunner {
	return hosttool.CustomRunner{Dir: r.dir, Proxy: r.agentProxy()}
}

func retestTools(r *Runtime) []actool.CoreTool {
	return hosttool.Retests{
		Registry:    r.taskRegistry(),
		Constraints: db.NewTaskConstraintStoreWithDB(r.pg),
		Records:     db.NewFindingStoreWithDB(r.pg),
		Store:       db.NewFindingRetestStoreWithDB(r.pg),
	}.Tools()
}

// hostTools assembles fresh tools for each run. Dynamic traffic settings and
// custom definitions are read at use time, never cached in the reset catalog.
func hostTools(coordinator *TaskCoordinator) func() ([]actool.CoreTool, map[string][]string) {
	r := coordinator.Runtime
	registry := r.taskRegistry()
	tasks := hosttool.Tasks{
		Registry:   registry,
		Engine:     r.engine,
		Actions:    taskToolActions{tasks: coordinator},
		Activities: db.NewActivityStoreWithDB(r.pg),
		Profiles:   db.NewLLMStoreWithDB(r.pg),
	}
	findings := hosttool.Findings{
		Registry: registry,
		Records:  db.NewFindingStoreWithDB(r.pg),
		Bindings: db.NewFindingTrafficBindingStoreWithDB(r.pg),
		Settings: db.NewSettingsStoreWithDB(r.pg),
		Evidence: r.evidence,
	}
	skillTools := hosttool.Skills{
		Context: r.ctx,
		Sync:    r.skillSync,
		Files:   skills.New(&config.Config{SkillDir: r.skillDir}),
	}
	platform := hosttool.Platform{
		Catalog: db.NewToolStoreWithDB(r.pg),
		MCP:     db.NewMCPStoreWithDB(r.pg),
		Assets:  r.assets,
	}
	runner := r.customToolRunner()
	return func() ([]actool.CoreTool, map[string][]string) {
		tools := append(r.HostTools(), tasks.Tools()...)
		tools = append(tools, findings.Tools()...)
		tools = append(tools, retestTools(r)...)
		tools = append(tools, skillTools.Tools()...)
		tools = append(tools, platform.Tools()...)
		custom, deferred, err := runner.Tools(platform.Catalog)
		if err != nil {
			log.Printf("[custom-tool] 加载失败: %v", err)
			return tools, nil
		}
		return append(tools, custom...), deferred
	}
}
