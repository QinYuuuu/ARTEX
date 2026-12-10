package component

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
)

// SideRequest exposes side-question use cases without HTTP or runtime handles.
// Prepare preserves the existing parent/checkpoint checks before body decoding.
type SideRequest interface {
	Prepare(context.Context, dto.SideRequestParentRef, bool) (dto.SideRequestContext, error)
	History(context.Context, dto.SideRequestContext, int64) (dto.SideRequestHistory, error)
	Submit(context.Context, dto.SideRequestContext, dto.SideRequestInput) (dto.SideRequestSubmission, error)
	Clear(context.Context, dto.SideQuestionParent) error
	Request(context.Context, string) (*dto.SideRequest, error)
	Cancel(context.Context, string) error
}
