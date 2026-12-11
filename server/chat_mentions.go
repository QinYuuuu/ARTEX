package server

import (
	"context"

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
