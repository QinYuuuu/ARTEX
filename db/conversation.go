package db

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/uptrace/bun"
)

// ConversationStore manages chat threads, profile bindings and activity history.
type ConversationStore interface {
	ListConversations() ([]*Conversation, error)
	GetConversation(int64) (*Conversation, error)
	GetAgentByKey(string) (*Agent, error)
	CreateConversation(string, string, *int64) (*Conversation, error)
	UpdateConversation(int64, ConversationPatch) (*Conversation, error)
	UpdateConversationProfile(int64, *int64) error
	DeleteConversation(int64) error
	DeleteConversations([]int64) ([]int64, error)
	ConvActivityList(int64, int64, int) ([]Activity, int64, error)
	ConvActivityPage(int64, int64, int) ([]Activity, bool, error)
	ConvActivityDetail(int64, int64) (string, error)
	AppendConvActivity(int64, Activity) (int64, error)
	RenameConversation(int64, string) error
	TouchConversation(int64) error
}

type conversationStore struct{ db *DB }

// NewConversationStore borrows the initialized shared connection.
func NewConversationStore() ConversationStore {
	d := GetDB()
	if d == nil {
		return nil
	}
	return &conversationStore{db: d}
}

func (s *conversationStore) GetAgentByKey(key string) (*Agent, error) {
	return NewAgentStoreWithDB(s.db).GetAgentByKey(key)
}

// Conversation is one ChatGPT-style chat thread bound to an agent key. It lives
// independent of the pentest exploration graph — see schema.sql §I.
type Conversation struct {
	ID           int64      `json:"id"`
	AgentKey     string     `json:"agent_key"`
	Title        string     `json:"title"`
	LLMProfileID *int64     `json:"llm_profile_id,omitempty"`
	Pinned       bool       `json:"pinned"`
	PinnedAt     *time.Time `json:"pinned_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

// ConversationPatch updates only the fields whose pointers are non-nil.
type ConversationPatch struct {
	Title  *string
	Pinned *bool
}

const convCols = `id, agent_key, title, llm_profile_id, pinned_at IS NOT NULL AS pinned, pinned_at, created_at, updated_at`

// CreateConversation opens a new chat thread for agentKey with an initial title.
// llmProfileID may be nil to use the globally active profile.
func (s *conversationStore) CreateConversation(agentKey, title string, llmProfileID *int64) (*Conversation, error) {
	if err := postgresTextError(agentKey, title); err != nil {
		return nil, err
	}
	var c Conversation
	err := s.db.RunInTx(context.Background(), func(ctx context.Context, tx Operator) error {
		// Own the new child row before locking its profile, matching DeleteProfileContext.
		values := map[string]any{"agent_key": agentKey, "title": title, "llm_profile_id": nil}
		if err := tx.Core.NewInsert().Table("conversations").Model(&values).Returning(convCols).Scan(ctx, &c); err != nil {
			return err
		}
		if llmProfileID == nil {
			return nil
		}
		if err := lockLLMProfileForReference(ctx, tx.Core, llmProfileID); err != nil {
			return err
		}
		return tx.Core.NewUpdate().Table("conversations").Set("llm_profile_id = ?", llmProfileID).
			Where("id = ?", c.ID).Returning(convCols).Scan(ctx, &c)
	})
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// UpdateConversationProfile sets (or clears) the LLM profile override for a conversation.
func (s *conversationStore) UpdateConversationProfile(id int64, llmProfileID *int64) error {
	return s.db.RunInTx(context.Background(), func(ctx context.Context, tx Operator) error {
		var conversationID int64
		err := tx.Core.NewSelect().Table("conversations").Column("id").
			Where("id = ?", id).For("UPDATE").Scan(ctx, &conversationID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := lockLLMProfileForReference(ctx, tx.Core, llmProfileID); err != nil {
			return err
		}
		_, err = tx.Core.NewUpdate().Table("conversations").Set("llm_profile_id = ?", llmProfileID).
			Where("id = ?", conversationID).Exec(ctx)
		return err
	})
}

// ListConversations returns all threads, most-recently-updated first.
func (s *conversationStore) ListConversations() ([]*Conversation, error) {
	out := []*Conversation{}
	err := s.db.Core.NewSelect().Table("conversations").ColumnExpr(convCols).
		OrderExpr("(pinned_at IS NOT NULL) DESC, pinned_at DESC NULLS LAST, updated_at DESC, id DESC").Scan(context.Background(), &out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// GetConversation returns one thread (nil, nil if absent).
func (s *conversationStore) GetConversation(id int64) (*Conversation, error) {
	var c Conversation
	err := s.db.Core.NewSelect().Table("conversations").ColumnExpr(convCols).Where("id = ?", id).Scan(context.Background(), &c)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// UpdateConversation applies a partial title/pin mutation and returns the updated
// row. Pinning an already-pinned conversation preserves its original pin order.
func (s *conversationStore) UpdateConversation(id int64, patch ConversationPatch) (*Conversation, error) {
	q := s.db.Core.NewUpdate().Table("conversations").Where("id = ?", id)
	if patch.Title != nil {
		if err := postgresTextError(*patch.Title); err != nil {
			return nil, err
		}
		q.Set("title = ?", *patch.Title)
	} else {
		q.Set("title = title")
	}
	if patch.Pinned != nil {
		if *patch.Pinned {
			q.Set("pinned_at = COALESCE(pinned_at, now())")
		} else {
			q.Set("pinned_at = NULL")
		}
	}
	var c Conversation
	err := q.Returning(convCols).Scan(context.Background(), &c)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// RenameConversation sets a thread's title. Kept for automatic first-message
// titles and compatibility with existing callers.
func (s *conversationStore) RenameConversation(id int64, title string) error {
	_, err := s.UpdateConversation(id, ConversationPatch{Title: &title})
	return err
}

// TouchConversation bumps updated_at so the thread floats to the top of the list.
func (s *conversationStore) TouchConversation(id int64) error {
	_, err := s.db.Core.NewUpdate().Table("conversations").Set("updated_at = now()").Where("id = ?", id).Exec(context.Background())
	return err
}

// DeleteConversation removes a thread; its activities cascade via FK.
func (s *conversationStore) DeleteConversation(id int64) error {
	_, err := s.db.Core.NewDelete().Table("conversations").Where("id = ?", id).Exec(context.Background())
	return err
}

// DeleteConversations removes existing threads in one statement and returns the
// ids that were actually present. Child activities and trigger runs cascade.
func (s *conversationStore) DeleteConversations(ids []int64) ([]int64, error) {
	deleted := make([]int64, 0, len(ids))
	if len(ids) == 0 {
		return deleted, nil
	}
	err := s.db.Core.NewDelete().Table("conversations").Where("id IN (?)", bun.In(ids)).Returning("id").Scan(context.Background(), &deleted)
	if err != nil {
		return nil, err
	}
	return deleted, nil
}

// AppendConvActivity records one step of a conversation (human message or an agent
// execution step) and returns its id. Mirrors ExplorationActivityStore.AppendActivity but
// keyed by conversation_id. Reuses the Activity struct (NodeID is ignored here).
func (s *conversationStore) AppendConvActivity(convID int64, a Activity) (int64, error) {
	values := map[string]any{
		"conversation_id": convID, "worker": bun.NullZero(utf8Clean(a.Worker)),
		"kind": bun.NullZero(utf8Clean(a.Kind)), "tool": bun.NullZero(utf8Clean(a.Tool)),
		"tool_use_id": bun.NullZero(utf8Clean(a.ToolUseID)), "is_error": a.IsError,
		"summary": bun.NullZero(utf8Clean(a.Summary)), "detail": bun.NullZero(utf8Clean(a.Detail)),
		"input_tokens": a.InputTokens, "output_tokens": a.OutputTokens,
		"cache_read_tokens": a.CacheReadTokens, "cache_write_tokens": a.CacheWriteTokens,
	}
	var id int64
	err := s.db.Core.NewInsert().Table("conversation_activities").Model(&values).Returning("id").Scan(context.Background(), &id)
	return id, err
}

func (s *conversationStore) conversationHistory(convID int64) *bun.SelectQuery {
	return s.db.Core.NewSelect().TableExpr("conversation_activities AS a").
		Column("a.id", "a.worker", "a.kind", "a.tool", "a.tool_use_id", "a.is_error", "a.summary", "a.created_at",
			"a.input_tokens", "a.output_tokens", "a.cache_read_tokens", "a.cache_write_tokens").
		Where("a.conversation_id = ?", convID)
}

// ConvActivityList returns a conversation's steps after sinceID (exclusive) with
// the summary-only column set (detail is lazy-loaded via ConvActivityDetail).
func (s *conversationStore) ConvActivityList(convID, sinceID int64, limit int) ([]Activity, int64, error) {
	if limit <= 0 {
		limit = 500
	}
	return activitySince(s.conversationHistory(convID), sinceID, limit)
}

// ConvActivityPage returns one page for reverse (newest-first) pagination: up to
// `limit` steps ending before id `before` (exclusive; before<=0 = the latest
// page), returned in ASCENDING id order. hasMore reports whether still-older steps
// exist before the returned window, so the client can stop loading earlier history
// on scroll-up. Summary-only columns (detail is lazy-loaded via ConvActivityDetail).
func (s *conversationStore) ConvActivityPage(convID, before int64, limit int) ([]Activity, bool, error) {
	return activityBefore(s.conversationHistory(convID), before, limit)
}

// ConvActivityDetail lazily returns the full detail blob for one step.
func (s *conversationStore) ConvActivityDetail(convID, id int64) (string, error) {
	var detail sql.NullString
	err := s.db.Core.NewSelect().Table("conversation_activities").Column("detail").
		Where("id = ?", id).Where("conversation_id = ?", convID).Scan(context.Background(), &detail)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return detail.String, err
}
