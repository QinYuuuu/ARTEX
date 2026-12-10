package exploration

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestIntentsRequestAndResponseShapes(t *testing.T) {
	for _, paged := range []bool{false, true} {
		t.Run(map[bool]string{false: "list", true: "page"}[paged], func(t *testing.T) {
			queries := mockcomponent.NewMockExploration(t)
			h := &Handler{queries: queries}
			path := "/?task=active&limit=oops"
			if paged {
				path += "&before=17"
			}
			r := httptest.NewRequest("GET", path, nil)
			in := dto.ExplorationIntentQuery{Task: "active", Limit: 300, Paged: paged}
			if paged {
				in.Before = 17
			}
			out := dto.ExplorationIntentPage{Items: []dto.ExplorationNode{}, HasMore: true, Paged: paged}
			queries.EXPECT().Intents(r.Context(), in).Return(out, nil).Once()
			w := httptest.NewRecorder()
			h.Intents(w, r)
			require.Equal(t, 200, w.Code)
			if paged {
				require.JSONEq(t, `{"items":[],"has_more":true}`, w.Body.String())
			} else {
				require.JSONEq(t, `[]`, w.Body.String())
			}
		})
	}
}

func TestNodeQueryAndErrorMapping(t *testing.T) {
	queries := mockcomponent.NewMockExploration(t)
	h := &Handler{queries: queries}
	r := httptest.NewRequest("GET", "/?task=7&page=2&size=bad&kind=fact,,%20hint%20&state=done&order=asc&q=hello", nil)
	queries.EXPECT().Nodes(r.Context(), dto.ExplorationNodeQuery{Task: "7", Page: 2, Size: 20, Kinds: []string{"fact", "hint"}, States: []string{"done"}, Asc: true, Query: "hello"}).Return(dto.ExplorationNodePage{}, errors.New("query failed")).Once()
	w := httptest.NewRecorder()
	h.Nodes(w, r)
	require.Equal(t, 500, w.Code)
	require.JSONEq(t, `{"error":"query failed"}`, w.Body.String())
	r = httptest.NewRequest("GET", "/?task=7&session=bad", nil)
	queries.EXPECT().History(r.Context(), dto.ExplorationHistoryQuery{Task: "7", Session: "bad", Limit: 200}).Return(dto.ExplorationHistoryPage{}, apperrors.New(apperrors.Invalid, "bad session")).Once()
	w = httptest.NewRecorder()
	h.History(w, r)
	require.Equal(t, 400, w.Code)
}

func TestStreamCursorHeadersAndEncoding(t *testing.T) {
	for _, tc := range []struct {
		header string
		since  int64
	}{{"19", 19}, {"bad", 7}, {"", 7}} {
		t.Run(tc.header, func(t *testing.T) {
			queries := mockcomponent.NewMockExploration(t)
			h := &Handler{queries: queries}
			r := httptest.NewRequest("GET", "/?task=active&since=7&intent=11", nil)
			r.Header.Set("Last-Event-ID", tc.header)
			task := dto.ExplorationTask{ID: "3", ExplorationID: 4}
			id := int64(11)
			queries.EXPECT().PrepareStream(r.Context(), "active").Return(task, nil).Once()
			queries.EXPECT().Stream(r.Context(), task, dto.ExplorationActivityQuery{Task: "active", Since: tc.since, Limit: 300, Intent: &id}, mock.Anything).RunAndReturn(func(_ context.Context, _ dto.ExplorationTask, _ dto.ExplorationActivityQuery, emit func(*dto.Activity) error) error {
				require.NoError(t, emit(&dto.Activity{Seq: 20, IntentID: "11", Summary: "line\nbreak"}))
				require.NoError(t, emit(nil))
				require.NoError(t, emit(nil))
				return nil
			}).Once()
			w := httptest.NewRecorder()
			h.Stream(w, r)
			require.Equal(t, "text/event-stream", w.Header().Get("Content-Type"))
			require.Equal(t, "no", w.Header().Get("X-Accel-Buffering"))
			require.True(t, w.Flushed)
			require.Contains(t, w.Body.String(), "id: 20\ndata: ")
			require.Contains(t, w.Body.String(), `line\nbreak`)
			require.Equal(t, 1, strings.Count(w.Body.String(), ": ping\n\n"))
		})
	}
}
