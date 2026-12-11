// Package exploration borrows task lookup, activity subscriptions and the
// narrow task operations used by finding follow-ups from the legacy runtime
// owner. It owns no task registry, locks, channels or background work.
package exploration

import (
	"errors"
	"sync"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
)

// TaskWork is the per-task surface a finding follow-up needs. The runtime owner
// keeps the task handle, execution gate and broadcaster; this adapter only
// forwards. PublishFollowUp publishes the activity row committed by this
// handle's successful AddFindingFollowUpIntent, so DB and SSE see the same row.
type TaskWork interface {
	BeginOperation() (end func(), ok bool)
	AddFindingFollowUpIntent(findingID, nodeID int64, description string, audit dto.Activity) (int64, error)
	DiscardOpenIntent(intentID int64) error
	AdmitFollowUp() (queued bool, err error)
	PublishFollowUp()
	Touch()
	IntentState(intentID int64) (string, bool)
}

type Runtime interface {
	TaskStatus(string) (string, bool)
	IsDeleting(string) bool
	ResolveTask(string) (dto.ExplorationTask, bool)
	Subscribe(string) (<-chan db.Activity, func())
	TaskWork(string) (TaskWork, bool)
	ChatAvailability() (ready bool, reason string)
	Stopping() bool
	StartConversation(dto.Conversation, string)
}

type Bindings struct {
	TaskStatusFunc        func(string) (string, bool)
	IsDeletingFunc        func(string) bool
	ResolveTaskFunc       func(string) (dto.ExplorationTask, bool)
	SubscribeFunc         func(string) (<-chan db.Activity, func())
	TaskWorkFunc          func(string) (TaskWork, bool)
	ChatAvailabilityFunc  func() (bool, string)
	StoppingFunc          func() bool
	StartConversationFunc func(dto.Conversation, string)
}

func (b Bindings) ResolveTask(id string) (dto.ExplorationTask, bool) { return b.ResolveTaskFunc(id) }
func (b Bindings) Subscribe(id string) (<-chan db.Activity, func())  { return b.SubscribeFunc(id) }

func (b Bindings) IsDeleting(id string) bool {
	return b.IsDeletingFunc != nil && b.IsDeletingFunc(id)
}

func (b Bindings) TaskWork(id string) (TaskWork, bool) {
	if b.TaskWorkFunc == nil {
		return nil, false
	}
	return b.TaskWorkFunc(id)
}

func (b Bindings) ChatAvailability() (bool, string) {
	if b.ChatAvailabilityFunc == nil {
		return false, "LLM 未就绪，无法复测"
	}
	return b.ChatAvailabilityFunc()
}

func (b Bindings) Stopping() bool {
	return b.StoppingFunc != nil && b.StoppingFunc()
}

func (b Bindings) StartConversation(c dto.Conversation, message string) {
	if b.StartConversationFunc != nil {
		b.StartConversationFunc(c, message)
	}
}

var runtimes sync.Map

func Register(cfg *config.Config, b Bindings) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("exploration runtime ID is required")
	}
	if b.ResolveTaskFunc == nil || b.SubscribeFunc == nil {
		return nil, errors.New("exploration bindings are incomplete")
	}
	id, value := cfg.RuntimeID, &b
	if _, loaded := runtimes.LoadOrStore(id, value); loaded {
		return nil, errors.New("exploration runtime is already registered")
	}
	return func() { runtimes.CompareAndDelete(id, value) }, nil
}
func Get(cfg *config.Config) (Runtime, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("exploration runtime ID is required")
	}
	value, ok := runtimes.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("exploration runtime is not initialized")
	}
	return *value.(*Bindings), nil
}

func (b Bindings) TaskStatus(id string) (string, bool) {
	if b.TaskStatusFunc == nil {
		return "", false
	}
	return b.TaskStatusFunc(id)
}
