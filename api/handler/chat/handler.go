// Package chat implements chat HTTP endpoints.
package chat

import (
	"net/http"

	"github.com/Autumn-27/artex/api/httpbase"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	chatcomponent "github.com/Autumn-27/artex/component/chat"
	mentions "github.com/Autumn-27/artex/component/chatmentions"
	"github.com/Autumn-27/artex/config"
)

type Handler struct {
	mentions component.ChatMentions
	chat     component.Chat
}

func New(cfg *config.Config, workDir string) (*Handler, error) {
	service, err := mentions.New(cfg)
	if err != nil {
		return nil, err
	}
	chat, err := chatcomponent.New(cfg, workDir)
	if err != nil {
		return nil, err
	}
	return &Handler{mentions: service, chat: chat}, nil
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	httpbase.WriteJSON(w, status, value)
}

func writeError(w http.ResponseWriter, err error) {
	httpbase.WriteError(w, err, apperrors.Invalid, apperrors.NotFound, apperrors.Conflict, apperrors.Unavailable, apperrors.RateLimited)
}
