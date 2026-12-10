// Package siderequest forwards use cases still owned by server during the
// handler migration. It contains no business rules and owns no runtime state.
package siderequest

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
)

// Bindings disappears when the side-question runtime and component migrate.
type Bindings struct {
	PrepareRequest func(context.Context, dto.SideRequestParentRef, bool) (dto.SideRequestContext, error)
	ReadHistory    func(context.Context, dto.SideRequestContext, int64) (dto.SideRequestHistory, error)
	SubmitRequest  func(context.Context, dto.SideRequestContext, dto.SideRequestInput) (dto.SideRequestSubmission, error)
	ClearHistory   func(context.Context, dto.SideQuestionParent) error
	ReadRequest    func(context.Context, string) (*dto.SideRequest, error)
	CancelRequest  func(context.Context, string) error
}

var _ component.SideRequest = Bindings{}

func (b Bindings) Prepare(ctx context.Context, in dto.SideRequestParentRef, snapshot bool) (dto.SideRequestContext, error) {
	return b.PrepareRequest(ctx, in, snapshot)
}
func (b Bindings) History(ctx context.Context, in dto.SideRequestContext, before int64) (dto.SideRequestHistory, error) {
	return b.ReadHistory(ctx, in, before)
}
func (b Bindings) Submit(ctx context.Context, in dto.SideRequestContext, question dto.SideRequestInput) (dto.SideRequestSubmission, error) {
	return b.SubmitRequest(ctx, in, question)
}
func (b Bindings) Clear(ctx context.Context, parent dto.SideQuestionParent) error {
	return b.ClearHistory(ctx, parent)
}
func (b Bindings) Request(ctx context.Context, id string) (*dto.SideRequest, error) {
	return b.ReadRequest(ctx, id)
}
func (b Bindings) Cancel(ctx context.Context, id string) error { return b.CancelRequest(ctx, id) }
