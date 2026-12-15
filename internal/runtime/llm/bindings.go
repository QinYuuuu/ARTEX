package llm

import (
	"errors"
	"sync"

	"github.com/Autumn-27/artex/config"
)

var runtimes sync.Map

// Keep the published execution resources private and share one binding across
// lookups. Rebinding the same owner creates a distinct registration token.
type binding struct{ Execution }

var _ ModelRuntime = (*binding)(nil)

var errAgentEnvironment = errors.New("model agent environment is not initialized")

// Bind publishes the existing model owner without initializing or replacing it.
// Releasing a binding does not close the owner's resources.
func Bind(cfg *config.Config, runtime *Runtime) (func(), error) {
	return bind(cfg, Execution{Runtime: runtime})
}

func (e Execution) hasAgentResources() bool {
	return e.Options != nil && e.Tasks != nil && e.Proxy.Settings != nil
}

// BindExecution publishes the application's agent resources with the same owner.
func BindExecution(cfg *config.Config, e Execution) (func(), error) {
	if !e.hasAgentResources() {
		return nil, errors.New("model agent environment is required")
	}
	return bind(cfg, e)
}

func bind(cfg *config.Config, e Execution) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("model runtime ID is required")
	}
	if e.Runtime == nil || e.llmHealth == nil {
		return nil, errors.New("model runtime is not initialized")
	}
	value := &binding{Execution: e}
	id := cfg.RuntimeID
	if _, loaded := runtimes.LoadOrStore(id, value); loaded {
		return nil, errors.New("model runtime is already registered")
	}
	return func() { runtimes.CompareAndDelete(id, value) }, nil
}

// Lookup borrows the model runtime published for this application.
func Lookup(cfg *config.Config) (ModelRuntime, error) {
	return lookup(cfg, false)
}

// LookupExecution also requires the resources used to rebuild agents.
func LookupExecution(cfg *config.Config) (ModelRuntime, error) {
	return lookup(cfg, true)
}

func lookup(cfg *config.Config, requireAgents bool) (ModelRuntime, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("model runtime ID is required")
	}
	value, ok := runtimes.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("model runtime is not initialized")
	}
	b := value.(*binding)
	if requireAgents && !b.hasAgentResources() {
		return nil, errAgentEnvironment
	}
	return b, nil
}
