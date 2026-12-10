// Package chat forwards use cases still owned by server during HTTP migration.
package chat

import (
	"context"
	"errors"
	"sync"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
)

type Bindings struct {
	PrepareTask   func(context.Context, string) (string, error)
	SendMessage   func(context.Context, string, dto.ChatInput) (dto.ChatResult, error)
	TaskStatus    func(context.Context, string) (bool, error)
	StopTask      func(context.Context, string) (string, error)
	BeginUpload   func(context.Context, string, string) (dto.ChatUploadTarget, error)
	SaveFile      func(context.Context, dto.ChatUploadTarget, dto.ChatUploadFile) (dto.ChatAttachment, error)
	ReleaseUpload func(context.Context, dto.ChatUploadTarget)
}

var _ component.Chat = Bindings{}

func (b Bindings) Prepare(ctx context.Context, task string) (string, error) {
	return b.PrepareTask(ctx, task)
}
func (b Bindings) Send(ctx context.Context, task string, in dto.ChatInput) (dto.ChatResult, error) {
	return b.SendMessage(ctx, task, in)
}
func (b Bindings) Status(ctx context.Context, task string) (bool, error) {
	return b.TaskStatus(ctx, task)
}
func (b Bindings) Stop(ctx context.Context, task string) (string, error) {
	return b.StopTask(ctx, task)
}
func (b Bindings) PrepareUpload(ctx context.Context, scope, id string) (dto.ChatUploadTarget, error) {
	return b.BeginUpload(ctx, scope, id)
}
func (b Bindings) SaveUpload(ctx context.Context, target dto.ChatUploadTarget, file dto.ChatUploadFile) (dto.ChatAttachment, error) {
	return b.SaveFile(ctx, target, file)
}
func (b Bindings) FinishUpload(ctx context.Context, target dto.ChatUploadTarget) {
	b.ReleaseUpload(ctx, target)
}

var runtimes sync.Map

// Register publishes bindings once. The runtime owner releases them on shutdown;
// constructing handlers never creates workers or replaces shared state.
func Register(cfg *config.Config, bindings Bindings) (func(), error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("chat runtime ID is required")
	}
	if bindings.PrepareTask == nil || bindings.SendMessage == nil || bindings.TaskStatus == nil || bindings.StopTask == nil ||
		bindings.BeginUpload == nil || bindings.SaveFile == nil || bindings.ReleaseUpload == nil {
		return nil, errors.New("chat bindings are incomplete")
	}
	id := cfg.RuntimeID
	value := &bindings
	if _, loaded := runtimes.LoadOrStore(id, value); loaded {
		return nil, errors.New("chat runtime is already registered")
	}
	return func() { runtimes.CompareAndDelete(id, value) }, nil
}

func Get(cfg *config.Config) (component.Chat, error) {
	if cfg == nil || cfg.RuntimeID == "" {
		return nil, errors.New("chat runtime ID is required")
	}
	value, ok := runtimes.Load(cfg.RuntimeID)
	if !ok {
		return nil, errors.New("chat runtime is not initialized")
	}
	return *value.(*Bindings), nil
}
