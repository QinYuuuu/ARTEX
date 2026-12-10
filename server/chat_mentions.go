package server

import (
	"context"
	"errors"
	"net/http"

	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component/chatmentions"
)

// composeChatMentionMessage delegates reference validation and snapshot assembly.
func (s *Server) composeChatMentionMessage(ctx context.Context, message string) (string, error) {
	cfg, err := s.httpConfig()
	if err != nil {
		return "", err
	}
	mentions, err := chatmentions.New(cfg)
	if err != nil {
		return "", err
	}
	return mentions.Compose(ctx, message)
}

func (s *Server) prepareChatMentionMessage(w http.ResponseWriter, r *http.Request, message string) (string, bool) {
	msg, err := s.composeChatMentionMessage(r.Context(), message)
	if err != nil {
		status := http.StatusInternalServerError
		var app *apperrors.Error
		if errors.As(err, &app) && app.Kind == apperrors.Invalid {
			status = http.StatusBadRequest
		}
		writeErr(w, status, err.Error())
		return "", false
	}
	return msg, true
}
