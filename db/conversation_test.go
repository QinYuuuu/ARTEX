package db_test

import (
	"sync"
	"testing"

	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDeleteConversationsReturnsExistingIDs(t *testing.T) {
	d := tests.InitTestDB(t)

	first, err := d.CreateConversation("mainagent", "batch-delete-first", nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := d.CreateConversation("mainagent", "batch-delete-second", nil)
	if err != nil {
		_ = d.DeleteConversation(first.ID)
		t.Fatal(err)
	}
	defer func() {
		_ = d.DeleteConversation(first.ID)
		_ = d.DeleteConversation(second.ID)
	}()

	missing := int64(1<<62 - 1)
	deleted, err := d.DeleteConversations([]int64{first.ID, missing, second.ID})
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
	pg := tests.InitTestDB(t)
	store := pg.Conversations()
	c, err := store.CreateConversation("mainagent", "first", nil)
	require.NoError(t, err)
	other, err := store.CreateConversation("mainagent", "second", nil)
	require.NoError(t, err)
	pin := true
	c, err = store.UpdateConversation(c.ID, db.ConversationPatch{Pinned: &pin})
	require.NoError(t, err)
	require.True(t, c.Pinned)
	pinnedAt := *c.PinnedAt
	title := "renamed"
	c, err = store.UpdateConversation(c.ID, db.ConversationPatch{Title: &title, Pinned: &pin})
	require.NoError(t, err)
	require.Equal(t, pinnedAt, *c.PinnedAt)
	list, err := store.ListConversations()
	require.NoError(t, err)
	require.Equal(t, c.ID, list[0].ID)
	first, err := store.AppendConvActivity(c.ID, db.Activity{Kind: "user", Summary: "hello", Detail: "full text"})
	require.NoError(t, err)
	second, err := store.AppendConvActivity(c.ID, db.Activity{Kind: "text", Summary: "reply"})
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
			_, err := store.UpdateConversation(c.ID, db.ConversationPatch{Pinned: &pin})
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
