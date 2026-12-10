package component

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
)

// Chat exposes task chat and attachment use cases without HTTP or runtime handles.
type Chat interface {
	Prepare(context.Context, string) (string, error)
	Send(context.Context, string, dto.ChatInput) (dto.ChatResult, error)
	Status(context.Context, string) (bool, error)
	Stop(context.Context, string) (string, error)
	PrepareUpload(context.Context, string, string) (dto.ChatUploadTarget, error)
	SaveUpload(context.Context, dto.ChatUploadTarget, dto.ChatUploadFile) (dto.ChatAttachment, error)
	FinishUpload(context.Context, dto.ChatUploadTarget)
}
