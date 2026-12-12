package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Autumn-27/artex/agent"
	conversationhandler "github.com/Autumn-27/artex/api/handler/conversation"
	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/db"
	legacy "github.com/Autumn-27/artex/internal/compat/conversation"
	"github.com/stretchr/testify/require"
)

func TestConversationRuntimeSharesStateAndCancellation(t *testing.T) {
	s := &Server{m: &Manager{}, ctx: t.Context(), chatBusy: map[string]bool{}, chatCancel: map[string]context.CancelCauseFunc{}}
	cfg, err := s.httpConfig()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.m.Close()) })
	first, err := legacy.Get(cfg)
	require.NoError(t, err)
	for range 2 {
		_, err := conversationhandler.New(cfg)
		require.NoError(t, err)
	}
	second, err := legacy.Get(cfg)
	require.NoError(t, err)
	var admitted atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if first.Acquire(7) {
				admitted.Add(1)
			}
		})
	}
	wg.Wait()
	require.Equal(t, int32(1), admitted.Load())
	require.True(t, second.Running([]int64{7})[7])
	require.False(t, second.Acquire(7))
	ctx, cancel := s.conversationRunContext(7, s.convBusyKey(7))
	defer cancel(nil)
	require.True(t, second.Cancel(7))
	require.ErrorIs(t, context.Cause(ctx), agent.AbortChatStoppedByUser)
	require.False(t, second.Cancel(8))
	require.Len(t, s.m.resourceReleases, 1)
	require.NoError(t, s.m.Close())
	_, err = legacy.Get(cfg)
	require.ErrorContains(t, err, "not initialized")
}

func TestConversationHTTPIntegration(t *testing.T) {
	pg := tests.InitSharedTestDB(t)
	s := &Server{m: &Manager{pg: pg, dir: t.TempDir()}, ctx: t.Context(), chatBusy: map[string]bool{}, chatCancel: map[string]context.CancelCauseFunc{}}
	cfg, err := s.httpConfig()
	require.NoError(t, err)
	// Release only the borrowed bindings here; the database fixture owns its pool.
	t.Cleanup(func() {
		for _, release := range s.m.resourceReleases {
			release()
		}
	})
	h, err := conversationhandler.New(cfg)
	require.NoError(t, err)
	call := func(fn http.HandlerFunc, method, id, seq, url, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, url, strings.NewReader(body))
		r.SetPathValue("id", id)
		r.SetPathValue("seq", seq)
		w := httptest.NewRecorder()
		fn(w, r)
		return w
	}
	w := call(h.Create, "POST", "", "", "/", `{"agent_key":" mainagent ","title":" test "}`)
	require.Equal(t, 200, w.Code, w.Body.String())
	var c struct {
		ID    int64  `json:"id"`
		Title string `json:"title"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &c))
	require.Equal(t, "test", c.Title)
	id := strconv.FormatInt(c.ID, 10)
	w = call(h.Rename, "PATCH", id, "", "/", `{"title":"  renamed  ","pinned":true}`)
	require.Equal(t, 200, w.Code)
	var updated struct {
		Title    string  `json:"title"`
		Pinned   bool    `json:"pinned"`
		PinnedAt *string `json:"pinned_at"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &updated))
	require.Equal(t, "renamed", updated.Title)
	require.True(t, updated.Pinned)
	require.NotNil(t, updated.PinnedAt)
	require.NotEmpty(t, *updated.PinnedAt)
	w = call(h.UpdateProfile, "PATCH", id, "", "/", `{"llm_profile_id":null}`)
	require.Equal(t, 200, w.Code)
	a, err := pg.AppendConvActivity(c.ID, db.Activity{Kind: "user", Summary: "summary", Detail: "full message"})
	require.NoError(t, err)
	w = call(h.Messages, "GET", id, "", "/?since=0", "")
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"hasMore":false`)
	require.NotContains(t, w.Body.String(), "full message")
	w = call(h.Detail, "GET", id, strconv.FormatInt(a, 10), "/", "")
	require.JSONEq(t, `{"detail":"full message"}`, w.Body.String())
	// Model unavailability and invalid input keep their existing status codes.
	w = call(h.Send, "POST", id, "", "/", `{"message":" "}`)
	require.Equal(t, 400, w.Code)
	w = call(h.Send, "POST", id, "", "/", `{"message":"hello"}`)
	require.Equal(t, 503, w.Code)
	w = call(h.Stop, "POST", id, "", "/", "")
	require.JSONEq(t, `{"status":"idle"}`, w.Body.String())
	runtime, _ := legacy.Get(cfg)
	require.True(t, runtime.Acquire(c.ID))
	ctx, cancel := s.conversationRunContext(c.ID, s.convBusyKey(c.ID))
	defer cancel(nil)
	w = call(h.List, "GET", "", "", "/", "")
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"running":true`)
	w = call(h.Stop, "POST", id, "", "/", "")
	require.JSONEq(t, `{"status":"stopping"}`, w.Body.String())
	require.ErrorIs(t, context.Cause(ctx), agent.AbortChatStoppedByUser)
	w = call(h.DeleteBatch, "POST", "", "", "/", `{"ids":[`+id+`,9223372036854775807,`+id+`]}`)
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"error":"conversation not found"`)
	got, err := pg.GetConversation(c.ID)
	require.NoError(t, err)
	require.Nil(t, got)
	w = call(h.Rename, "PATCH", id, "", "/", "{")
	require.Equal(t, 404, w.Code, "missing conversation must precede malformed body")
}
