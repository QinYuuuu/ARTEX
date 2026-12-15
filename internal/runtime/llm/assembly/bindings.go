// Package assembly connects model execution to agent options and host tools.
// These components already depend on the model runtime, so the runtime itself
// cannot import their implementations.
package assembly

import (
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/agentoptions"
	"github.com/Autumn-27/artex/component/agenttool"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/internal/runtime/hosttool"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

// Bind attaches the application registry and options to both model execution
// and tool assembly. Publish the shared task and chat slot only on success.
func Bind(cfg *config.Config, owner *llmruntime.Runtime, target *llmruntime.TaskExecution,
	policy component.InterceptPolicy, tools hosttool.Resources) (func(), error) {
	var err error
	tools.Options, err = agentoptions.New(cfg)
	if err != nil {
		return nil, err
	}
	tools.Registry, err = taskruntime.Lookup(cfg)
	if err != nil {
		return nil, err
	}
	execution := llmruntime.Execution{
		Runtime: owner, Dir: tools.Runner.Dir, Proxy: tools.Runner.Proxy,
		Options: tools.Options, Interceptor: policy, Tasks: tools.Registry,
	}
	if tools.Engine != nil {
		execution.Assembler, err = agenttool.New(cfg, tools)
		if err != nil {
			return nil, err
		}
	}
	release, err := llmruntime.BindExecution(cfg, execution)
	if err != nil {
		return nil, err
	}
	target.Execution, target.Recorder = execution, tools.Evidence
	return release, nil
}
