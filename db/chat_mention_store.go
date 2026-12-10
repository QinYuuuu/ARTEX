package db

import (
	"context"
	"errors"
)

var ErrChatMentionUnavailable = errors.New("管理后台数据源(PostgreSQL)未连接")

type ChatMentionStore interface {
	Search(context.Context, string, string, string) (ChatMentionPage, error)
}

type chatMentionStore struct {
	db *DB
}

// ChatMentions borrows this connection; it does not open or close its pool.
func (d *DB) ChatMentions() ChatMentionStore { return &chatMentionStore{db: d} }

func (s *chatMentionStore) Search(ctx context.Context, kind, query, cursor string) (ChatMentionPage, error) {
	if s.db == nil {
		return ChatMentionPage{}, ErrChatMentionUnavailable
	}
	return s.db.SearchChatMentionsPage(ctx, kind, query, cursor)
}
