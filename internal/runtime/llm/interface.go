package llm

import (
	"github.com/Autumn-27/artex/common/dto"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/Autumn-27/norma/llm"
)

// ModelRuntime is the shared model API for components. Startup owns
// initialization and shutdown of the underlying Runtime.
type ModelRuntime interface {
	Current() (dto.ModelConfig, string, bool)
	ActiveConfig() (dto.ModelConfig, string, bool)
	LoadProfileConfig(int64) (dto.ModelConfig, bool)
	ProfileAvailable(int64) bool
	ProviderForProfile(int64) (llm.Provider, dto.ModelConfig, bool)
	DirectProvider() (llm.Provider, dto.ModelConfig, bool)
	Ready() bool
	ChatReady() bool
	TaskAvailable(taskruntime.LLMState, ...string) bool

	HealthSnapshot() map[int64]dto.LLMHealthState
	ResetHealth(int64)
	RecordingEnabled() bool
	SetRecordingEnabled(bool)
	ApplyRetryPolicy()
	InvalidateProfiles()

	// Components that rebuild agents use LookupExecution to check that
	// all agent resources are available before committing configuration.
	Apply(dto.ModelConfig, string) error
	ReapplyActive()
	Rebuild() error
	RefreshAgents()
}
