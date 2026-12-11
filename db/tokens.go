package db

import "context"

// TokenStore reads completed-run consumption using the shared PostgreSQL pool.
type TokenStore interface {
	Daily(context.Context, int) ([]DailyTokenBucket, error)
	Conversations(context.Context) ([]ConvTokenSummary, error)
}

type tokenStore struct{ db *DB }

var _ TokenStore = (*tokenStore)(nil)

// NewTokenStore borrows the initialized shared connection.
func NewTokenStore() TokenStore {
	pg := GetDB()
	if pg == nil {
		return nil
	}
	return NewTokenStoreWithDB(pg)
}

func NewTokenStoreWithDB(db *DB) TokenStore { return &tokenStore{db: db} }

type DailyTokenBucket struct {
	Day             string
	InputTokens     int
	OutputTokens    int
	CacheReadTokens int
}

type ConvTokenSummary struct {
	LLMProfileID     *int64
	CreatedAt        string
	InputTokens      int
	OutputTokens     int
	CacheReadTokens  int
	CacheWriteTokens int
}

// Daily groups result rows by UTC day, retaining the rolling cutoff and order.
func (s *tokenStore) Daily(ctx context.Context, days int) ([]DailyTokenBucket, error) {
	if s.db == nil || s.db.Core == nil {
		return nil, ErrDBUninitialized
	}
	var out []DailyTokenBucket
	err := s.db.Core.NewSelect().TableExpr("activity").
		ColumnExpr("TO_CHAR(DATE_TRUNC('day', created_at AT TIME ZONE 'UTC'), 'YYYY-MM-DD') AS day").
		ColumnExpr("COALESCE(SUM(input_tokens), 0) AS input_tokens").
		ColumnExpr("COALESCE(SUM(output_tokens), 0) AS output_tokens").
		ColumnExpr("COALESCE(SUM(cache_read_tokens), 0) AS cache_read_tokens").
		Where("kind = ?", "result").
		Where("created_at >= NOW() - (? * INTERVAL '1 day')", days).
		GroupExpr("day").OrderExpr("day").Scan(ctx, &out)
	return out, err
}

// Conversations retains empty conversations and PostgreSQL's timestamp text.
func (s *tokenStore) Conversations(ctx context.Context) ([]ConvTokenSummary, error) {
	if s.db == nil || s.db.Core == nil {
		return nil, ErrDBUninitialized
	}
	out := []ConvTokenSummary{}
	err := s.db.Core.NewSelect().TableExpr("conversations AS c").
		ColumnExpr("c.llm_profile_id, c.created_at::text AS created_at").
		ColumnExpr("COALESCE(SUM(ca.input_tokens), 0) AS input_tokens").
		ColumnExpr("COALESCE(SUM(ca.output_tokens), 0) AS output_tokens").
		ColumnExpr("COALESCE(SUM(ca.cache_read_tokens), 0) AS cache_read_tokens").
		ColumnExpr("COALESCE(SUM(ca.cache_write_tokens), 0) AS cache_write_tokens").
		Join("LEFT JOIN conversation_activities AS ca ON ca.conversation_id = c.id AND ca.kind = ?", "result").
		GroupExpr("c.id").Scan(ctx, &out)
	return out, err
}
