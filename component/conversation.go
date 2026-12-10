package component

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
)

// Conversation separates request decoding from chat thread use cases. Get runs
// before decoding mutation bodies to preserve the existing error precedence.
type Conversation interface {
	Ready(context.Context) error
	Get(context.Context, int64) (dto.Conversation, error)
	List(context.Context) ([]dto.ConversationListItem, error)
	Create(context.Context, dto.ConversationCreate) (dto.Conversation, error)
	Rename(context.Context, dto.Conversation, dto.ConversationPatch) (dto.Conversation, error)
	UpdateProfile(context.Context, dto.Conversation, *int64) error
	Delete(context.Context, dto.Conversation) error
	DeleteBatch(context.Context, []int64) ([]dto.ConversationDeleteItem, error)
	Messages(context.Context, dto.Conversation, dto.ConversationMessageQuery) (dto.ConversationMessages, error)
	Detail(context.Context, dto.Conversation, int64) (string, error)
	Send(context.Context, dto.Conversation, dto.ChatInput) error
	Stop(context.Context, dto.Conversation) (string, error)
}
