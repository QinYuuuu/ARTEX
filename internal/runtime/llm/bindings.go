package llm

import (
	"errors"
	"sync"

	"github.com/Autumn-27/artex/config"
)

var runtimes sync.Map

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
	// Use a distinct registration token even when the same owner is rebound.
	value := &e
	id := cfg.RuntimeID
	if _, loaded := runtimes.LoadOrStore(id, value); loaded {
		return nil, errors.New("model runtime is already registered")
	}
	return func() { runtimes.CompareAndDelete(id, value) }, nil
}

// Lookup borrows the model owner published for this application.
func Lookup(cfg *config.Config) (*Runtime, error) {
	e, err := lookup(cfg)
	if err != nil {
		return nil, err
	}
	return e.Runtime, nil
}

// LookupExecution returns a detached view so callers cannot change the binding.
func LookupExecution(cfg *config.Config) (Execution, error) {
	e, err := lookup(cfg)
	if err != nil {
		return Execution{}, err
	}
	if !e.hasAgentResources() {
		return Execution{}, errors.New("model agent environment is not initialized")
	}
	return *e, nil
}

func lookup(cfg *config.Config) (*Execution, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("model runtime ID is required")
	}
	value, ok := runtimes.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("model runtime is not initialized")
	}
	return value.(*Execution), nil
}
