package chat

import (
	"errors"
	"net/http/httptest"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	mentions "github.com/Autumn-27/artex/component/chatmentions"
	"github.com/Autumn-27/artex/config"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
	"github.com/stretchr/testify/require"
)

func TestNewRequiresRuntime(t *testing.T) {
	for _, cfg := range []*config.Config{nil, {}, {RuntimeID: t.Name()}} {
		h, err := New(cfg)
		require.Nil(t, h)
		require.ErrorContains(t, err, "create chat mentions component")
	}
}

func TestMissingDatabasePreservesValidationOrder(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	release, err := legacydb.Register(cfg, nil)
	require.NoError(t, err)
	t.Cleanup(release)
	service, err := mentions.New(cfg)
	require.NoError(t, err)
	h := &Handler{mentions: service}
	for _, tt := range []struct {
		query  string
		status int
	}{
		{"?kind=unsupported", 400},
		{"?cursor=invalid", 503},
		{"", 503},
	} {
		w := httptest.NewRecorder()
		h.SearchMentions(w, httptest.NewRequest("GET", "/api/chat/mentions"+tt.query, nil))
		require.Equal(t, tt.status, w.Code)
	}
}

func TestSearchMentionsQueryAndResponse(t *testing.T) {
	r := httptest.NewRequest("GET", "/api/chat/mentions?kind=asset&q=+example+&cursor=next", nil)
	service := mockcomponent.NewMockChatMentions(t)
	service.EXPECT().Search(r.Context(), dto.ChatMentionSearch{
		Kind: "asset", Query: " example ", Cursor: "next",
	}).Return(dto.ChatMentionPage{
		Items: []dto.ChatMention{{Kind: "ip", ID: 42, Label: "127.0.0.1", Description: "local"}}, NextCursor: "later",
	}, nil).Once()
	w := httptest.NewRecorder()
	(&Handler{mentions: service}).SearchMentions(w, r)
	require.Equal(t, 200, w.Code)
	require.Equal(t, "application/json", w.Header().Get("Content-Type"))
	require.JSONEq(t, `{"items":[{"kind":"ip","id":42,"label":"127.0.0.1","description":"local"}],"next_cursor":"later"}`, w.Body.String())
}

func TestSearchMentionsEmptyResults(t *testing.T) {
	for _, tt := range []struct {
		name  string
		items []dto.ChatMention
		body  string
	}{
		{"empty", []dto.ChatMention{}, `{"items":[]}`},
		{"null", nil, `{"items":null}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/api/chat/mentions", nil)
			service := mockcomponent.NewMockChatMentions(t)
			service.EXPECT().Search(r.Context(), dto.ChatMentionSearch{}).Return(dto.ChatMentionPage{Items: tt.items}, nil).Once()
			w := httptest.NewRecorder()
			(&Handler{mentions: service}).SearchMentions(w, r)
			require.Equal(t, 200, w.Code)
			require.JSONEq(t, tt.body, w.Body.String())
		})
	}
}

func TestSearchMentionsErrors(t *testing.T) {
	for _, tt := range []struct {
		err    error
		status int
	}{
		{apperrors.New(apperrors.Invalid, "引用类型无效或搜索关键词超过 200 字"), 400},
		{apperrors.New(apperrors.Invalid, "分页位置无效，请重新搜索"), 400},
		{apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接"), 503},
		{errors.New("query failed"), 500},
	} {
		t.Run(tt.err.Error(), func(t *testing.T) {
			r := httptest.NewRequest("GET", "/api/chat/mentions", nil)
			service := mockcomponent.NewMockChatMentions(t)
			service.EXPECT().Search(r.Context(), dto.ChatMentionSearch{}).Return(dto.ChatMentionPage{}, tt.err).Once()
			w := httptest.NewRecorder()
			(&Handler{mentions: service}).SearchMentions(w, r)
			require.Equal(t, tt.status, w.Code)
			require.Equal(t, "application/json", w.Header().Get("Content-Type"))
			require.JSONEq(t, `{"error":"`+tt.err.Error()+`"}`, w.Body.String())
		})
	}
}
