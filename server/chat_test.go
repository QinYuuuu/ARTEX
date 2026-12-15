package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/agent"
	chathandler "github.com/Autumn-27/artex/api/handler/chat"
	"github.com/Autumn-27/artex/api/handler/conversation"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/chatruntime"
	"github.com/stretchr/testify/require"
)

func chatHandlerForTest(t *testing.T, s *Server) *chathandler.Handler {
	t.Helper()
	cfg, err := s.bindRuntime()
	require.NoError(t, err)
	t.Cleanup(s.shutdownForTest)
	h, err := chathandler.New(cfg, s.dir)
	require.NoError(t, err)
	return h
}

func startChatForTest(t *testing.T, s *Server, id string, cancel context.CancelCauseFunc) {
	t.Helper()
	require.NoError(t, s.chatTurns.WithLock(func(turns *chatruntime.Locked) error {
		turns.Start(id, cancel)
		return nil
	}))
}

func (s *Server) finishTaskChat(taskID string, cancel context.CancelCauseFunc) {
	s.chatTurns.Finish(taskID, cancel, agent.AbortChatTurnFinished)
}

func conversationHandlerForTest(t *testing.T, s *Server) *conversation.Handler {
	t.Helper()
	cfg, err := s.bindRuntime()
	require.NoError(t, err)
	h, err := conversation.New(cfg)
	require.NoError(t, err)
	return h
}

func TestChatHandlerConfigDoesNotInitializeDatabaseAndReleasesBinding(t *testing.T) {
	require.Nil(t, db.GetDB())
	s := testServer(&Runtime{life: &Lifetime{}})
	t.Cleanup(s.shutdownForTest)
	s.ctx = t.Context()
	cfg, err := s.bindRuntime()
	require.NoError(t, err)
	startChatForTest(t, s, "7", nil)
	for _, version := range []string{"dev", "v1.2.3"} {
		h, err := chathandler.New(cfg, s.dir)
		require.NoError(t, err)
		require.NotNil(t, h)
		api, token := routerForTest(t, s, version)
		w := httptest.NewRecorder()
		api.ServeHTTP(w, httptest.NewRequest("GET", "/api/health", nil))
		require.Equal(t, 200, w.Code)
		require.JSONEq(t, `{"ok":true,"service":"artex","version":"`+version+`"}`, w.Body.String())
		req := httptest.NewRequest("POST", "/api/gc", nil)
		w = httptest.NewRecorder()
		api.ServeHTTP(w, req)
		require.Equal(t, 401, w.Code)
		req.Header.Set("Authorization", "Bearer "+token)
		w = httptest.NewRecorder()
		api.ServeHTTP(w, req)
		require.Equal(t, 200, w.Code)
		state, err := chatruntime.Lookup(cfg)
		require.NoError(t, err)
		require.Same(t, &s.chatTurns, state)
		require.True(t, state.Busy("7"))
		execution, err := chatruntime.LookupExecution(cfg)
		require.NoError(t, err)
		require.Equal(t, s.chatExecution(), execution)
	}
	require.Nil(t, db.GetDB(), "constructing handlers must not initialize a database")
	require.Len(t, s.life.releases, 1)
	s.shutdownForTest()
	_, err = chatruntime.LookupExecution(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, err = chatruntime.Lookup(cfg)
	require.ErrorContains(t, err, "not initialized")
	_, err = chathandler.New(cfg, s.dir)
	require.ErrorContains(t, err, "not initialized")
}

func TestRuntimeConfigReturnsIndependentStartupSnapshot(t *testing.T) {
	t.Setenv("ARTEX_BTW_MAX_OUTPUT_TOKENS", "8192")
	t.Setenv("ARTEX_SKILL_DIR", "changed-environment")
	s := testServer(&Runtime{life: &Lifetime{}})
	t.Cleanup(s.shutdownForTest)
	s.ctx = t.Context()
	s.skillDir = t.TempDir()
	s.configPath = filepath.Join(t.TempDir(), "startup.json")
	s.sideRequestOutputTokens = 2048
	bound, err := s.bindRuntime()
	require.NoError(t, err)
	cfg := s.RuntimeConfig()
	require.Equal(t, *bound, cfg)
	require.Equal(t, s.skillDir, cfg.SkillDir)
	require.Equal(t, s.configPath, cfg.FilePath)
	require.Equal(t, 2048, cfg.SideRequestOutputTokens)
	require.Empty(t, cfg.Database.DSN, "runtime bindings must not retain database credentials")
	require.NotEmpty(t, cfg.RuntimeID)
	cfg.RuntimeID = ""
	cfg.SkillDir = ""
	require.NotEmpty(t, s.RuntimeConfig().RuntimeID)
	require.Equal(t, s.skillDir, s.RuntimeConfig().SkillDir)
	require.Len(t, s.life.releases, 1)
}

// TestChatUnavailableReasonDistinguishesStates pins the operator-facing message
// to the actual configuration state: nothing configured vs. configured-but-not-
// activated must read differently so the user knows what to do.
func TestChatUnavailableReasonDistinguishesStates(t *testing.T) {
	s := newTestServer(t, t.TempDir(), "")
	defer s.shutdownForTest()
	startTestServer(t, s)

	// Start from a clean profile table; other tests in the shared DB may have left rows.
	llmStore := db.NewLLMStoreWithDB(s.pg)
	existing, _ := llmStore.ListProfiles()
	for _, p := range existing {
		if p.IsDefault {
			// The active profile cannot be deleted directly; clear the flag first.
			_, _ = s.pg.BunDB.DB.Exec(`UPDATE llm_profiles SET is_default=false WHERE id=$1`, p.ID)
		}
		_ = llmStore.DeleteProfileContext(context.Background(), p.ID)
	}

	if reason := s.agents.ChatUnavailableReason(); !strings.Contains(reason, "尚未配置") {
		t.Fatalf("no-profile reason=%q, want 尚未配置", reason)
	}

	id, err := llmStore.SaveProfile(&db.LLMProfile{Name: "p1", Format: "anthropic", Model: "claude-x", APIKey: "sk-test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = s.pg.BunDB.DB.Exec(`UPDATE llm_profiles SET is_default=false WHERE id=$1`, id)
		_ = llmStore.DeleteProfileContext(context.Background(), id)
	})

	// Profile exists but is not activated.
	if reason := s.agents.ChatUnavailableReason(); !strings.Contains(reason, "没有已激活") {
		t.Fatalf("inactive reason=%q, want 没有已激活", reason)
	}

	// Once activated, the reason no longer claims a missing/inactive config.
	if err := llmStore.SetActiveProfile(id); err != nil {
		t.Fatal(err)
	}
	if reason := s.agents.ChatUnavailableReason(); strings.Contains(reason, "尚未配置") || strings.Contains(reason, "没有已激活") {
		t.Fatalf("active reason=%q should not report missing/inactive", reason)
	}
}

// TestResolveChatAgentHonoursConversationProfile is the regression guard for the
// reported bug: a conversation that picked a valid profile must resolve a chat
// agent even when NO global profile is active, so the send precheck stops
// rejecting it with "LLM 未配置".
func TestResolveChatAgentHonoursConversationProfile(t *testing.T) {
	s := newTestServer(t, t.TempDir(), "")
	defer s.shutdownForTest()
	// Use an isolated runtime without applying the host environment.
	startTestServer(t, s)
	models := s.agents
	llmStore := db.NewLLMStoreWithDB(s.pg)
	id, err := llmStore.SaveProfile(&db.LLMProfile{Name: "conv-pick", Format: "anthropic", Model: "claude-x", APIKey: "sk-test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = llmStore.DeleteProfileContext(context.Background(), id) })

	// A conversation that pinned this profile resolves a chat agent despite the
	// nil global fallback; without the fix the send precheck rejected it outright.
	if models.ResolveChat("mainagent", &id) == nil {
		t.Fatalf("resolveChatAgent(conversation with valid profile) = nil; global fallback wrongly gates the pick")
	}

	// With neither a pick nor a global fallback there is genuinely nothing to run.
	if models.ResolveChat("mainagent", nil) != nil {
		t.Fatalf("resolveChatAgent with neither pick nor global config should be nil")
	}
}

func TestConversationBatchDeleteReportsMissing(t *testing.T) {
	s := newTestServer(t, t.TempDir(), "")
	h, token := newTestRouter(t, s)
	conversations := db.NewConversationStore()
	first, err := conversations.CreateConversation("mainagent", "batch-http-first", nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := conversations.CreateConversation("mainagent", "batch-http-second", nil)
	if err != nil {
		_ = conversations.DeleteConversation(first.ID)
		t.Fatal(err)
	}
	defer func() {
		_ = conversations.DeleteConversation(first.ID)
		_ = conversations.DeleteConversation(second.ID)
	}()
	missing := int64(1<<62 - 1)
	body, _ := json.Marshal(map[string]any{"ids": []int64{first.ID, missing, second.ID}})
	req := httptest.NewRequest(http.MethodPost, "/api/conversations/delete/batch", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("batch delete status=%d body=%s", rec.Code, rec.Body.String())
	}
	var response struct {
		Items []dto.ConversationDeleteItem `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Items) != 3 || !response.Items[0].OK || response.Items[1].OK || !response.Items[2].OK {
		t.Fatalf("batch delete response=%+v", response.Items)
	}
	for _, id := range []int64{first.ID, second.ID} {
		if conversation, err := conversations.GetConversation(id); err != nil || conversation != nil {
			t.Fatalf("conversation %d still exists: %+v err=%v", id, conversation, err)
		}
	}
	if response.Items[1].Error == "" {
		t.Fatalf("missing conversation %s must include an error", fmt.Sprint(missing))
	}
}
