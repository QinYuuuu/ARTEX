package db

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestTokenStoreQueries(t *testing.T) {
	pg, _ := initTestDB(t)
	store := NewTokenStoreWithDB(pg)
	daily, err := store.Daily(t.Context(), 7)
	require.NoError(t, err)
	require.Empty(t, daily)
	conversations, err := store.Conversations(t.Context())
	require.NoError(t, err)
	require.Equal(t, []ConvTokenSummary{}, conversations)

	// Keep the session timezone different from the UTC grouping boundary.
	pg.BunDB.DB.SetMaxOpenConns(1)
	_, err = pg.BunDB.DB.Exec(`SET TIME ZONE 'Asia/Shanghai'`)
	require.NoError(t, err)
	var now time.Time
	require.NoError(t, pg.BunDB.DB.QueryRow(`SELECT now()`).Scan(&now))
	midnight := now.UTC().Truncate(24 * time.Hour)
	var first, second int64
	require.NoError(t, pg.BunDB.DB.QueryRow(`INSERT INTO explorations(goal) VALUES('first') RETURNING id`).Scan(&first))
	require.NoError(t, pg.BunDB.DB.QueryRow(`INSERT INTO explorations(goal) VALUES('second') RETURNING id`).Scan(&second))
	for _, row := range []struct {
		id     int64
		kind   string
		at     time.Time
		tokens int
	}{
		{first, "result", midnight.Add(-time.Second), 1},
		{second, "result", midnight.Add(-time.Second), 2},
		{first, "result", midnight, 4},
		{first, "tool_use", midnight, 1000},
		{first, "result", now.Add(-8 * 24 * time.Hour), 2000},
	} {
		_, err := pg.BunDB.DB.Exec(`INSERT INTO activity(exploration_id, kind, created_at, input_tokens, output_tokens, cache_read_tokens)
   VALUES($1,$2,$3,$4,$4*2,$4*3)`, row.id, row.kind, row.at, row.tokens)
		require.NoError(t, err)
	}
	daily, err = store.Daily(t.Context(), 7)
	require.NoError(t, err)
	require.Equal(t, []DailyTokenBucket{
		{Day: midnight.Add(-time.Second).Format("2006-01-02"), InputTokens: 3, OutputTokens: 6, CacheReadTokens: 9},
		{Day: midnight.Format("2006-01-02"), InputTokens: 4, OutputTokens: 8, CacheReadTokens: 12},
	}, daily)

	var profile int64
	require.NoError(t, pg.BunDB.DB.QueryRow(`INSERT INTO llm_profiles(name, format, model) VALUES('token-fixture','openai','fixture') RETURNING id`).Scan(&profile))
	chats := &conversationStore{db: pg}
	empty, err := chats.CreateConversation("planner", "empty", nil)
	require.NoError(t, err)
	used, err := chats.CreateConversation("planner", "used", &profile)
	require.NoError(t, err)
	for _, activity := range []Activity{
		{Kind: "result", InputTokens: new(1), OutputTokens: new(2), CacheReadTokens: new(3), CacheWriteTokens: new(4)},
		{Kind: "result", InputTokens: new(10), OutputTokens: new(20), CacheReadTokens: new(30), CacheWriteTokens: new(40)},
		{Kind: "tool_use", InputTokens: new(1000), OutputTokens: new(2000), CacheReadTokens: new(3000), CacheWriteTokens: new(4000)},
	} {
		_, err := chats.AppendConvActivity(used.ID, activity)
		require.NoError(t, err)
	}
	var emptyTime, usedTime string
	require.NoError(t, pg.BunDB.DB.QueryRow(`SELECT created_at::text FROM conversations WHERE id=$1`, empty.ID).Scan(&emptyTime))
	require.NoError(t, pg.BunDB.DB.QueryRow(`SELECT created_at::text FROM conversations WHERE id=$1`, used.ID).Scan(&usedTime))
	conversations, err = store.Conversations(t.Context())
	require.NoError(t, err)
	require.ElementsMatch(t, []ConvTokenSummary{
		{CreatedAt: emptyTime},
		{LLMProfileID: &profile, CreatedAt: usedTime, InputTokens: 11, OutputTokens: 22, CacheReadTokens: 33, CacheWriteTokens: 44},
	}, conversations)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = store.Daily(ctx, 7)
	require.ErrorIs(t, err, context.Canceled)
	_, err = store.Conversations(ctx)
	require.ErrorIs(t, err, context.Canceled)
	require.NoError(t, pg.BunDB.Ping()) // Store borrows, never closes, the pool.
}

func TestTokenStoreRequiresInitializedDatabase(t *testing.T) {
	store := NewTokenStoreWithDB(nil)
	_, err := store.Daily(t.Context(), 7)
	require.ErrorIs(t, err, ErrDBUninitialized)
	_, err = store.Conversations(t.Context())
	require.ErrorIs(t, err, ErrDBUninitialized)
}
