package db

import (
	"io"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConversationStoresBorrowConnection(t *testing.T) {
	var pg *DB
	require.Nil(t, NewConversationStore())
	require.Nil(t, NewLLMStoreWithDB(pg))
	require.Nil(t, NewInterceptStoreWithDB(pg))

	pg = &DB{}
	for _, store := range []any{&conversationStore{db: pg}, NewLLMStoreWithDB(pg), NewInterceptStoreWithDB(pg)} {
		require.NotNil(t, store)
		require.NotImplements(t, (*io.Closer)(nil), store)
	}
}

func TestConversationStoreProfileAndInterception(t *testing.T) {
	owner, _ := initTestDB(t)
	pg := &DB{Operator: owner.Operator}
	conversations, profiles, approvals := &conversationStore{db: pg}, NewLLMStoreWithDB(pg), NewInterceptStoreWithDB(pg)
	agent, err := conversations.GetAgentByKey("planner")
	require.NoError(t, err)
	require.NotNil(t, agent)
	active, err := approvals.ActiveInterceptProfileID()
	require.NoError(t, err)
	require.Zero(t, active)
	id, err := profiles.SaveProfile(&LLMProfile{Name: "chat", Format: "openai", Model: "local", APIKey: "test"})
	require.NoError(t, err)
	require.NoError(t, profiles.SetActiveProfile(id))
	active, err = approvals.ActiveInterceptProfileID()
	require.NoError(t, err)
	require.Equal(t, id, active)

	c, err := conversations.CreateConversation(agent.Key, "review", &id)
	require.NoError(t, err)
	exists, err := approvals.ConversationExists(c.ID)
	require.NoError(t, err)
	require.True(t, exists)
	seq, err := approvals.AppendConvActivity(c.ID, Activity{Kind: "text", Detail: "review requested"})
	require.NoError(t, err)
	detail, err := conversations.ConvActivityDetail(c.ID, seq)
	require.NoError(t, err)
	require.Equal(t, "review requested", detail)
	require.NoError(t, conversations.DeleteConversation(c.ID))
	exists, err = approvals.ConversationExists(c.ID)
	require.NoError(t, err)
	require.False(t, exists)
	require.NoError(t, owner.Ping())
}

func TestDeleteConversationsReturnsExistingIDs(t *testing.T) {
	pg, _ := initTestDB(t)
	store := &conversationStore{db: pg}

	first, err := store.CreateConversation("mainagent", "batch-delete-first", nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.CreateConversation("mainagent", "batch-delete-second", nil)
	if err != nil {
		_ = store.DeleteConversation(first.ID)
		t.Fatal(err)
	}
	defer func() {
		_ = store.DeleteConversation(first.ID)
		_ = store.DeleteConversation(second.ID)
	}()

	missing := int64(1<<62 - 1)
	deleted, err := store.DeleteConversations([]int64{first.ID, missing, second.ID})
	if err != nil {
		t.Fatal(err)
	}
	seen := make(map[int64]bool, len(deleted))
	for _, id := range deleted {
		seen[id] = true
	}
	if !seen[first.ID] || !seen[second.ID] || seen[missing] || len(deleted) != 2 {
		t.Fatalf("deleted=%v, want existing ids only", deleted)
	}
}

func TestConversationStoreIntegration(t *testing.T) {
	pg, _ := initTestDB(t)
	store := &conversationStore{db: pg}
	c, err := store.CreateConversation("mainagent", "first", nil)
	require.NoError(t, err)
	other, err := store.CreateConversation("mainagent", "second", nil)
	require.NoError(t, err)
	pin := true
	c, err = store.UpdateConversation(c.ID, ConversationPatch{Pinned: &pin})
	require.NoError(t, err)
	require.True(t, c.Pinned)
	pinnedAt := *c.PinnedAt
	title := "renamed"
	c, err = store.UpdateConversation(c.ID, ConversationPatch{Title: &title, Pinned: &pin})
	require.NoError(t, err)
	require.Equal(t, pinnedAt, *c.PinnedAt)
	list, err := store.ListConversations()
	require.NoError(t, err)
	require.Equal(t, c.ID, list[0].ID)
	first, err := store.AppendConvActivity(c.ID, Activity{Kind: "user", Summary: "hello", Detail: "full text"})
	require.NoError(t, err)
	second, err := store.AppendConvActivity(c.ID, Activity{Kind: "text", Summary: "reply"})
	require.NoError(t, err)
	page, more, err := store.ConvActivityPage(c.ID, 0, 1)
	require.NoError(t, err)
	require.True(t, more)
	require.Equal(t, second, page[0].ID)
	tail, cursor, err := store.ConvActivityList(c.ID, first, 1000)
	require.NoError(t, err)
	require.Len(t, tail, 1)
	require.Equal(t, second, cursor)
	detail, err := store.ConvActivityDetail(c.ID, first)
	require.NoError(t, err)
	require.Equal(t, "full text", detail)
	detail, err = store.ConvActivityDetail(other.ID, first)
	require.NoError(t, err)
	require.Empty(t, detail)
	// Concurrent pin operations retain the original pin timestamp.
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			_, err := store.UpdateConversation(c.ID, ConversationPatch{Pinned: &pin})
			assert.NoError(t, err)
		})
	}
	wg.Wait()
	got, err := store.GetConversation(c.ID)
	require.NoError(t, err)
	require.Equal(t, pinnedAt, *got.PinnedAt)
	deleted, err := store.DeleteConversations([]int64{c.ID, other.ID, 1 << 62})
	require.NoError(t, err)
	require.ElementsMatch(t, []int64{c.ID, other.ID}, deleted)
	got, err = store.GetConversation(c.ID)
	require.NoError(t, err)
	require.Nil(t, got)
	tail, _, err = store.ConvActivityList(c.ID, 0, 1000)
	require.NoError(t, err)
	require.Empty(t, tail)
	// A Store never takes ownership of the shared pool.
	require.NoError(t, pg.Ping())
}
