// Package chat implements chat HTTP endpoints.
package chat

import (
	"encoding/json"
	"errors"
	"net/http"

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

func New(cfg *config.Config) (*Handler, error) {
	service, err := mentions.New(cfg)
	if err != nil {
		return nil, err
	}
	chat, err := chatcomponent.New(cfg)
	if err != nil {
		return nil, err
	}
	return &Handler{mentions: service, chat: chat}, nil
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	var app *apperrors.Error
	if errors.As(err, &app) {
		switch app.Kind {
		case apperrors.Invalid:
			status = http.StatusBadRequest
		case apperrors.NotFound:
			status = http.StatusNotFound
		case apperrors.Conflict:
			status = http.StatusConflict
		case apperrors.Unavailable:
			status = http.StatusServiceUnavailable
		case apperrors.RateLimited:
			status = http.StatusTooManyRequests
		}
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}
