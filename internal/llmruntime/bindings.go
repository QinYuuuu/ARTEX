package llmruntime

import (
	"errors"
	"sync"

	"github.com/Autumn-27/artex/config"
)

var runtimes sync.Map

type runtimeBinding struct{ runtime *Runtime }

// Bind publishes the existing model owner without initializing or replacing it.
// Releasing a binding does not close the owner's resources.
func Bind(cfg *config.Config, runtime *Runtime) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("model runtime ID is required")
	}
	if runtime == nil || runtime.llmHealth == nil {
		return nil, errors.New("model runtime is not initialized")
	}
	// Use a distinct registration token even when the same owner is rebound.
	value := &runtimeBinding{runtime}
	id := cfg.RuntimeID
	if _, loaded := runtimes.LoadOrStore(id, value); loaded {
		return nil, errors.New("model runtime is already registered")
	}
	return func() { runtimes.CompareAndDelete(id, value) }, nil
}

// Lookup borrows the model owner published for this application.
func Lookup(cfg *config.Config) (*Runtime, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("model runtime ID is required")
	}
	value, ok := runtimes.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("model runtime is not initialized")
	}
	return value.(*runtimeBinding).runtime, nil
}
