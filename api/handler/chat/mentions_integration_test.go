package chat

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/common/tests"
	mentions "github.com/Autumn-27/artex/component/chatmentions"
	"github.com/Autumn-27/artex/config"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
	"github.com/stretchr/testify/require"
)

func TestSearchMentionsPostgres(t *testing.T) {
	pg := tests.InitTestDB(t)
	cfg := &config.Config{RuntimeID: t.Name()}
	release, err := legacydb.Register(cfg, pg)
	require.NoError(t, err)
	t.Cleanup(release)
	service, err := mentions.New(cfg)
	require.NoError(t, err)
	h := &Handler{mentions: service}
	for i := range 23 {
		name := fmt.Sprintf("chat-mention-integration-%02d", i)
		_, err := pg.Exec(`INSERT INTO companies(name,nkey) VALUES($1,$1)`, name)
		require.NoError(t, err)
	}
	search := func(query, cursor string, status int) dto.ChatMentionPage {
		t.Helper()
		params := url.Values{"kind": {"company"}, "q": {query}, "cursor": {cursor}}
		w := httptest.NewRecorder()
		h.SearchMentions(w, httptest.NewRequest("GET", "/api/chat/mentions?"+params.Encode(), nil))
		require.Equal(t, status, w.Code, w.Body.String())
		var page dto.ChatMentionPage
		if status == 200 {
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
		}
		return page
	}
	first := search(" chat-mention-integration- ", "", 200)
	require.Len(t, first.Items, 20)
	require.NotEmpty(t, first.NextCursor)
	second := search("chat-mention-integration-", first.NextCursor, 200)
	require.Len(t, second.Items, 3)
	require.Empty(t, second.NextCursor)
	seen := make(map[int64]bool)
	for _, item := range append(first.Items, second.Items...) {
		require.Equal(t, "company", item.Kind)
		require.False(t, seen[item.ID])
		seen[item.ID] = true
	}
	search("changed", first.NextCursor, 400)
	search("", "invalid", 400)
	empty := search("no-matching-mention", "", 200)
	require.NotNil(t, empty.Items)
	require.Empty(t, empty.Items)
}
