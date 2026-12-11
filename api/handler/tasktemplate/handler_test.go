package tasktemplate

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

func call(h http.HandlerFunc, body, id string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/", strings.NewReader(body))
	r.SetPathValue("id", id)
	w := httptest.NewRecorder()
	h(w, r)
	return w
}

func TestReadyBeforePathAndBody(t *testing.T) {
	c := mocks.NewMockTaskTemplates(t)
	h := &Handler{templates: c}
	c.EXPECT().Ready(mock.Anything).Return(apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")).Times(4)
	for _, handle := range []http.HandlerFunc{h.List, h.Create, h.Update, h.Delete} {
		w := call(handle, strings.Repeat("x", maxRequestBytes+1), "invalid")
		require.Equal(t, 503, w.Code)
		require.JSONEq(t, `{"error":"管理后台数据源(PostgreSQL)未连接"}`, w.Body.String())
	}
}

func TestDecodeErrors(t *testing.T) {
	for _, tc := range []struct {
		body   string
		status int
	}{
		{"", 400}, {`{`, 400}, {`[]`, 400}, {`{} {}`, 400}, {`{"name":1}`, 400}, {`{"category_id":"7"}`, 400},
		{`{"intercept_rules":{}}`, 400}, {`{"intercept_rules":[{"enabled":"yes"}]}`, 400},
		{`{"name":"` + strings.Repeat("x", maxRequestBytes) + `"}`, 413},
		{`{}` + strings.Repeat(" ", maxRequestBytes), 413},
	} {
		c := mocks.NewMockTaskTemplates(t)
		h := &Handler{templates: c}
		c.EXPECT().Ready(mock.Anything).Return(nil).Twice()
		for _, handle := range []http.HandlerFunc{h.Create, h.Update} {
			w := call(handle, tc.body, "7")
			require.Equal(t, tc.status, w.Code, w.Body.String())
			require.Equal(t, "application/json", w.Header().Get("Content-Type"))
		}
	}
}

func TestPathErrorsPrecedeBody(t *testing.T) {
	c := mocks.NewMockTaskTemplates(t)
	h := &Handler{templates: c}
	c.EXPECT().Ready(mock.Anything).Return(nil).Times(6)
	for _, id := range []string{"", "abc", "9223372036854775808"} {
		for _, handle := range []http.HandlerFunc{h.Update, h.Delete} {
			w := call(handle, `{`, id)
			require.Equal(t, 400, w.Code)
			require.JSONEq(t, `{"error":"bad task template id"}`, w.Body.String())
		}
	}
}

func ptr[T any](v T) *T { return &v }

func TestPatchPresence(t *testing.T) {
	for _, tc := range []struct {
		body  string
		patch dto.TaskTemplatePatch
	}{
		{`{}`, dto.TaskTemplatePatch{}}, {`null`, dto.TaskTemplatePatch{}},
		{`{"name":null,"description":null,"goal":null}`, dto.TaskTemplatePatch{}},
		{`{"goal":"  changed  "}`, dto.TaskTemplatePatch{Goal: ptr("  changed  ")}},
		{`{"category_id":null,"intercept_rules":null}`, dto.TaskTemplatePatch{SetCategoryID: true, SetInterceptRules: true}},
		{`{"category_id":7,"intercept_rules":[]}`, dto.TaskTemplatePatch{CategoryID: ptr(int64(7)), SetCategoryID: true, InterceptRules: []dto.TaskAssetInterceptRuleInput{}, SetInterceptRules: true}},
		{`{"unknown":true}`, dto.TaskTemplatePatch{}},
		{`{"CATEGORY_ID":7}`, dto.TaskTemplatePatch{CategoryID: ptr(int64(7))}},
	} {
		t.Run(tc.body, func(t *testing.T) {
			c := mocks.NewMockTaskTemplates(t)
			h := &Handler{templates: c}
			c.EXPECT().Ready(mock.Anything).Return(nil).Once()
			c.EXPECT().Update(mock.Anything, int64(7), tc.patch).Return(&dto.TaskTemplate{ID: 7}, nil).Once()
			require.Equal(t, 200, call(h.Update, tc.body, "007").Code)
		})
	}
}

func TestCreateAndResponseContracts(t *testing.T) {
	c := mocks.NewMockTaskTemplates(t)
	h := &Handler{templates: c}
	c.EXPECT().Ready(mock.Anything).Return(nil).Times(4)
	row := &dto.TaskTemplate{ID: 7, Name: "n", Description: "d", Goal: "g", InterceptRules: []dto.TaskAssetInterceptRuleInput{}, CreatedAt: time.Unix(100, 0).UTC(), UpdatedAt: time.Unix(200, 0).UTC()}
	c.EXPECT().Create(mock.Anything, dto.TaskTemplateInput{Name: " n ", Description: "d", Goal: "g"}).Return(row, nil).Once()
	w := call(h.Create, `{"name":" n ","description":"d","goal":"g","unknown":true}`, "")
	require.Equal(t, 201, w.Code)
	require.JSONEq(t, `{"id":7,"name":"n","description":"d","goal":"g","category_id":null,"intercept_rules":[],"created_at":"1970-01-01T00:01:40Z","updated_at":"1970-01-01T00:03:20Z"}`, w.Body.String())
	c.EXPECT().Create(mock.Anything, dto.TaskTemplateInput{}).Return(nil, apperrors.New(apperrors.Invalid, "name required")).Once()
	require.Equal(t, 400, call(h.Create, `null`, "").Code)
	c.EXPECT().List(mock.Anything).Return([]dto.TaskTemplate{}, nil).Once()
	require.JSONEq(t, `{"templates":[]}`, call(h.List, "", "").Body.String())
	c.EXPECT().Delete(mock.Anything, int64(7)).Return(nil).Once()
	w = call(h.Delete, "ignored", "007")
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"deleted":7}`, w.Body.String())
}

func TestErrors(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
	}{
		{apperrors.New(apperrors.Invalid, "invalid"), 400}, {apperrors.New(apperrors.Conflict, "模板名称已存在"), 409},
		{apperrors.New(apperrors.NotFound, "task template not found"), 404}, {errors.New("store failed"), 500},
	} {
		c := mocks.NewMockTaskTemplates(t)
		h := &Handler{templates: c}
		c.EXPECT().Ready(mock.Anything).Return(nil).Times(4)
		c.EXPECT().Create(mock.Anything, dto.TaskTemplateInput{}).Return(nil, tc.err).Once()
		c.EXPECT().Update(mock.Anything, int64(0), dto.TaskTemplatePatch{}).Return(nil, tc.err).Once()
		c.EXPECT().Delete(mock.Anything, int64(-1)).Return(tc.err).Once()
		c.EXPECT().List(mock.Anything).Return(nil, tc.err).Once()
		require.Equal(t, tc.status, call(h.Create, `{}`, "").Code)
		require.Equal(t, tc.status, call(h.Update, `{}`, "0").Code)
		require.Equal(t, tc.status, call(h.Delete, "", "-1").Code)
		require.Equal(t, 500, call(h.List, "", "").Code)
	}
}
