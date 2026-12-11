package db

import (
	"context"
	"errors"
)

var ErrChatMentionUnavailable = errors.New("管理后台数据源(PostgreSQL)未连接")

type ChatMentionStore interface {
	Finding(int64) (*DBFinding, error)
	Assets([]int64) ([]*Asset, error)
	Company(int64) (*Company, error)
	Scope(int64) ([]ScopeRule, error)
	Search(context.Context, string, string, string) (ChatMentionPage, error)
}

type chatMentionStore struct {
	db *DB
}

// NewChatMentionStore borrows the initialized shared connection.
func NewChatMentionStore() ChatMentionStore { return GetDB().ChatMentions() }

// ChatMentions borrows this connection; it does not open or close its pool.
func (d *DB) ChatMentions() ChatMentionStore { return &chatMentionStore{db: d} }

func (s *chatMentionStore) Search(ctx context.Context, kind, query, cursor string) (ChatMentionPage, error) {
	if s.db == nil {
		return ChatMentionPage{}, ErrChatMentionUnavailable
	}
	return s.db.SearchChatMentionsPage(ctx, kind, query, cursor)
}

func (s *chatMentionStore) Finding(id int64) (*DBFinding, error) {
	if s.db == nil {
		return nil, ErrChatMentionUnavailable
	}
	return s.db.GetFinding(id)
}

func (s *chatMentionStore) Assets(ids []int64) ([]*Asset, error) {
	if s.db == nil {
		return nil, ErrChatMentionUnavailable
	}
	return s.db.Assets().GetByIDs(ids)
}

func (s *chatMentionStore) Company(id int64) (*Company, error) {
	if s.db == nil {
		return nil, ErrChatMentionUnavailable
	}
	return s.db.Companies().GetCompany(id)
}

func (s *chatMentionStore) Scope(id int64) ([]ScopeRule, error) {
	if s.db == nil {
		return nil, ErrChatMentionUnavailable
	}
	return s.db.Companies().GetScope(id)
}
