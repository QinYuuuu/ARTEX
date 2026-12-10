package component

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
)

// ChatMentions searches records available for references in chat messages.
type ChatMentions interface {
	Search(context.Context, dto.ChatMentionSearch) (dto.ChatMentionPage, error)
}
