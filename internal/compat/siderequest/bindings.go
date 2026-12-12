// Package siderequest adapts the remaining snapshot and model execution
// operations during migration. It contains no business rules or runtime state.
package siderequest

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
	sideruntime "github.com/Autumn-27/artex/internal/runtime/siderequest"
	"github.com/Autumn-27/norma/llm"
)

// Runtime contains only the operations still owned by the legacy runtime.
type Runtime interface {
	Ready() bool
	LatestSnapshot(dto.SideQuestionParent) *dto.SideQuestionSnapshot
	CheckModel(dto.SideQuestionModel) error
	Runs() *sideruntime.State
	Provider(dto.SideQuestionModel) (llm.Provider, error)
	Run(context.Context, context.CancelFunc, dto.SideRequest, dto.SideQuestionParent, llm.Provider, dto.SideQuestionSnapshot, string)
}

// Bindings disappears when the side-question runtime and component migrate.
type Bindings struct {
	ReadyFunc          func() bool
	LatestSnapshotFunc func(dto.SideQuestionParent) *dto.SideQuestionSnapshot
	CheckModelFunc     func(dto.SideQuestionModel) error
	RunsFunc           func() *sideruntime.State
	ProviderFunc       func(dto.SideQuestionModel) (llm.Provider, error)
	RunFunc            func(context.Context, context.CancelFunc, dto.SideRequest, dto.SideQuestionParent, llm.Provider, dto.SideQuestionSnapshot, string)
}

var _ Runtime = Bindings{}

func (b Bindings) Ready() bool { return b.ReadyFunc() }
func (b Bindings) LatestSnapshot(parent dto.SideQuestionParent) *dto.SideQuestionSnapshot {
	return b.LatestSnapshotFunc(parent)
}
func (b Bindings) CheckModel(model dto.SideQuestionModel) error { return b.CheckModelFunc(model) }
func (b Bindings) Runs() *sideruntime.State                     { return b.RunsFunc() }
func (b Bindings) Provider(model dto.SideQuestionModel) (llm.Provider, error) {
	return b.ProviderFunc(model)
}
func (b Bindings) Run(ctx context.Context, cancel context.CancelFunc, request dto.SideRequest, parent dto.SideQuestionParent, provider llm.Provider, snapshot dto.SideQuestionSnapshot, question string) {
	b.RunFunc(ctx, cancel, request, parent, provider, snapshot, question)
}
