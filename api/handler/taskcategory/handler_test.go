package taskcategory

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	mocks "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func request(h http.HandlerFunc, body, id string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/", strings.NewReader(body))
	r.SetPathValue("id", id)
	w := httptest.NewRecorder()
	h(w, r)
	return w
}

func TestDecodeAndPathErrors(t *testing.T) {
	for _, tc := range []struct {
		name, body, id string
		status         int
	}{
		{"malformed", `{`, "7", 400},
		{"wrong name type", `{"name":42}`, "7", 400},
		{"oversized", `{"name":"` + strings.Repeat("x", maxRequestBytes) + `"}`, "7", 413},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &Handler{categories: mocks.NewMockTaskCategories(t)}
			for _, handle := range []http.HandlerFunc{h.Create, h.Rename} {
				w := request(handle, tc.body, tc.id)
				require.Equal(t, tc.status, w.Code, w.Body.String())
				require.Equal(t, "application/json", w.Header().Get("Content-Type"))
			}
		})
	}
	h := &Handler{categories: mocks.NewMockTaskCategories(t)}
	for _, id := range []string{"", "abc", "9223372036854775808"} {
		for _, handle := range []http.HandlerFunc{h.Rename, h.Delete} {
			w := request(handle, `{`, id)
			require.Equal(t, 400, w.Code)
			require.JSONEq(t, `{"error":"bad task category id"}`, w.Body.String())
		}
	}
}

func TestNameDecodingPreservesProtocol(t *testing.T) {
	for _, tc := range []struct{ body, name string }{
		{`{}`, ""}, {`null`, ""}, {`{"name":null}`, ""}, {`{"name":"  a  b  "}`, "  a  b  "},
		{`{"name":"a","extra":true} {}`, "a"},
	} {
		t.Run(tc.body, func(t *testing.T) {
			c := mocks.NewMockTaskCategories(t)
			c.EXPECT().Create(mock.Anything, tc.name).Return(nil, apperrors.New(apperrors.Invalid, "validation")).Once()
			w := request((&Handler{categories: c}).Create, tc.body, "")
			require.Equal(t, 400, w.Code)
			require.JSONEq(t, `{"error":"validation"}`, w.Body.String())
		})
	}
}

func TestCategoryResponses(t *testing.T) {
	c := mocks.NewMockTaskCategories(t)
	h := &Handler{categories: c}
	row := &dto.TaskCategory{ID: 7, Name: "分类", TaskCount: 2, CreatedAt: time.Unix(100, 0).UTC(), UpdatedAt: time.Unix(200, 0).UTC()}
	expected := `{"id":7,"name":"分类","task_count":2,"created_at":"1970-01-01T00:01:40Z","updated_at":"1970-01-01T00:03:20Z"}`
	c.EXPECT().Create(mock.Anything, "分类").Return(row, nil).Once()
	w := request(h.Create, `{"name":"分类"}`, "")
	require.Equal(t, 201, w.Code)
	require.JSONEq(t, expected, w.Body.String())
	c.EXPECT().Rename(mock.Anything, int64(7), "分类").Return(row, nil).Once()
	w = request(h.Rename, `{"name":"分类"}`, "007")
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, expected, w.Body.String())
	c.EXPECT().List(mock.Anything).Return([]dto.TaskCategory{}, nil).Once()
	w = request(h.List, "", "")
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"categories":[]}`, w.Body.String())
	c.EXPECT().Delete(mock.Anything, int64(7)).Return(nil).Once()
	w = request(h.Delete, "ignored", "007")
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"deleted":7}`, w.Body.String())
}

func TestErrorMapping(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
	}{
		{apperrors.New(apperrors.Invalid, "invalid"), 400},
		{apperrors.New(apperrors.Conflict, "分类名称已存在"), 409},
		{apperrors.New(apperrors.NotFound, "task category not found"), 404},
		{errors.New("database failed"), 500},
	} {
		t.Run(tc.err.Error(), func(t *testing.T) {
			c := mocks.NewMockTaskCategories(t)
			h := &Handler{categories: c}
			c.EXPECT().Create(mock.Anything, "x").Return(nil, tc.err).Once()
			c.EXPECT().Rename(mock.Anything, int64(0), "x").Return(nil, tc.err).Once()
			c.EXPECT().Delete(mock.Anything, int64(-1)).Return(tc.err).Once()
			c.EXPECT().List(mock.Anything).Return(nil, tc.err).Once()
			require.Equal(t, tc.status, request(h.Create, `{"name":"x"}`, "").Code)
			require.Equal(t, tc.status, request(h.Rename, `{"name":"x"}`, "0").Code)
			require.Equal(t, tc.status, request(h.Delete, "", "-1").Code)
			require.Equal(t, 500, request(h.List, "", "").Code)
		})
	}
}
