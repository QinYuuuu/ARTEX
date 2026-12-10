package chatmentions

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestSearchKindsAndQueryNormalization(t *testing.T) {
	for _, kind := range []string{"", "finding", "company", "asset", "endpoint", "ip", "app", "root_domain", "subdomain", "service"} {
		t.Run("kind="+kind, func(t *testing.T) {
			store := mockdb.NewMockChatMentionStore(t)
			query := strings.Repeat("字", 200)
			store.EXPECT().Search(t.Context(), kind, query, "cursor").Return(db.ChatMentionPage{
				Items: []db.ChatMention{{Kind: "ip", ID: 42, Label: "127.0.0.1", Description: "local"}}, NextCursor: "next",
			}, nil).Once()
			out, err := (&service{store: store}).Search(t.Context(), dto.ChatMentionSearch{Kind: kind, Query: "\t " + query + "\n", Cursor: "cursor"})
			require.NoError(t, err)
			require.Equal(t, dto.ChatMentionPage{
				Items: []dto.ChatMention{{Kind: "ip", ID: 42, Label: "127.0.0.1", Description: "local"}}, NextCursor: "next",
			}, out)
		})
	}
}

func TestSearchRejectsInvalidInputBeforeStore(t *testing.T) {
	for _, in := range []dto.ChatMentionSearch{{Kind: "unsupported"}, {Query: strings.Repeat("字", 201)}} {
		store := mockdb.NewMockChatMentionStore(t)
		_, err := (&service{store: store}).Search(t.Context(), in)
		var app *apperrors.Error
		require.ErrorAs(t, err, &app)
		require.Equal(t, apperrors.Invalid, app.Kind)
		require.EqualError(t, err, "引用类型无效或搜索关键词超过 200 字")
	}
}

func TestSearchPreservesEmptyResults(t *testing.T) {
	for _, items := range [][]db.ChatMention{nil, {}} {
		store := mockdb.NewMockChatMentionStore(t)
		store.EXPECT().Search(t.Context(), "", "", "").Return(db.ChatMentionPage{Items: items}, nil).Once()
		out, err := (&service{store: store}).Search(t.Context(), dto.ChatMentionSearch{})
		require.NoError(t, err)
		require.Empty(t, out.Items)
		require.Equal(t, items == nil, out.Items == nil)
	}
}

func TestSearchClassifiesStoreErrors(t *testing.T) {
	for _, tt := range []struct {
		err  error
		kind apperrors.Kind
	}{
		{fmt.Errorf("cursor: %w", db.ErrInvalidChatMentionCursor), apperrors.Invalid},
		{db.ErrChatMentionUnavailable, apperrors.Unavailable},
	} {
		store := mockdb.NewMockChatMentionStore(t)
		store.EXPECT().Search(t.Context(), "", "", "").Return(db.ChatMentionPage{}, tt.err).Once()
		_, err := (&service{store: store}).Search(t.Context(), dto.ChatMentionSearch{})
		var app *apperrors.Error
		require.ErrorAs(t, err, &app)
		require.Equal(t, tt.kind, app.Kind)
		require.EqualError(t, err, tt.err.Error())
	}
	store := mockdb.NewMockChatMentionStore(t)
	want := errors.New("query failed")
	store.EXPECT().Search(t.Context(), "", "", "").Return(db.ChatMentionPage{}, want).Once()
	_, err := (&service{store: store}).Search(t.Context(), dto.ChatMentionSearch{})
	require.ErrorIs(t, err, want)
}
