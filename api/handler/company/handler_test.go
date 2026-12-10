package company

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	mocks "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestMutationProtocol(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		scope      bool
		status     int
	}{
		{"invalid create JSON", `{`, false, 400},
		{"invalid scope item", `{"scope":[42]}`, false, 400},
		{"invalid scope container", `{"scope":{}}`, true, 400},
		{"large create", `{"name":"` + strings.Repeat("x", maxCompanyMutationBodyBytes) + `"}`, false, 413},
		{"large scope", `{"scope":["` + strings.Repeat("x", maxCompanyMutationBodyBytes) + `"]}`, true, 413},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := mocks.NewMockCompany(t)
			c.EXPECT().Ready(mock.Anything).Return(nil).Once()
			h := &Handler{companies: c}
			r := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
			r.SetPathValue("id", "7")
			w := httptest.NewRecorder()
			if tc.scope {
				h.UpdateScope(w, r)
			} else {
				h.Create(w, r)
			}
			require.Equal(t, tc.status, w.Code, w.Body.String())
		})
	}
}

func TestCreateAndScopeResults(t *testing.T) {
	c := mocks.NewMockCompany(t)
	h := &Handler{companies: c}
	c.EXPECT().Ready(mock.Anything).Return(nil).Twice()
	c.EXPECT().Create(mock.Anything, dto.CompanyCreate{Name: "  Acme  ", Scope: []dto.CompanyScopeInput{{Value: "example.com"}, {Kind: "keyword", Value: "Acme"}}}).Return(dto.CompanyCreateResult{ID: 7, Created: true, Added: 2}, nil).Once()
	w := httptest.NewRecorder()
	h.Create(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"name":"  Acme  ","scope":["example.com",{"kind":"keyword","value":"Acme"}]}`)))
	require.Equal(t, 201, w.Code)
	require.JSONEq(t, `{"id":7,"created":true,"scope_added":2,"scope_skipped":0,"scope_invalid":0}`, w.Body.String())
	c.EXPECT().UpdateScope(mock.Anything, int64(7), dto.CompanyScopeUpdate{Scope: []dto.CompanyScopeInput{}, Reason: "manual", Reset: true}).Return(dto.CompanyScopeResult{Warnings: []string{"bad IP"}}, nil).Once()
	r := httptest.NewRequest("POST", "/", strings.NewReader(`{"scope":[],"reason":"manual","reset":true}`))
	r.SetPathValue("id", "7")
	w = httptest.NewRecorder()
	h.UpdateScope(w, r)
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"added":0,"skipped":0,"invalid":0,"warnings":["bad IP"]}`, w.Body.String())
}

func TestDeleteOptionalBody(t *testing.T) {
	for _, tc := range []struct {
		body         string
		status       int
		deleteAssets bool
	}{
		{"", 200, false}, {"  ", 200, false}, {`{}`, 200, false}, {`null`, 200, false}, {`{"delete_assets":true}`, 200, true},
		{`{`, 400, false}, {`{} {}`, 400, false}, {`{} garbage`, 400, false},
	} {
		t.Run(tc.body, func(t *testing.T) {
			c := mocks.NewMockCompany(t)
			c.EXPECT().Ready(mock.Anything).Return(nil).Once()
			if tc.status == 200 {
				c.EXPECT().Delete(mock.Anything, int64(-7), tc.deleteAssets).Return(int64(4), nil).Once()
			}
			r := httptest.NewRequest("DELETE", "/", strings.NewReader(tc.body))
			r.SetPathValue("id", "-7")
			w := httptest.NewRecorder()
			(&Handler{companies: c}).Delete(w, r)
			require.Equal(t, tc.status, w.Code, w.Body.String())
			if tc.status == 200 {
				require.JSONEq(t, `{"deleted":1,"assets_deleted":4}`, w.Body.String())
			}
		})
	}
}

func TestAvailabilityAndPathPrecedence(t *testing.T) {
	for _, unavailable := range []bool{false, true} {
		for _, method := range []string{"Create", "Get", "Delete", "UpdateScope"} {
			t.Run(fmt.Sprint(unavailable, method), func(t *testing.T) {
				c := mocks.NewMockCompany(t)
				var err error
				if unavailable {
					err = apperrors.New(apperrors.Unavailable, "database unavailable")
				}
				c.EXPECT().Ready(mock.Anything).Return(err).Once()
				h := &Handler{companies: c}
				handlers := map[string]http.HandlerFunc{"Create": h.Create, "Get": h.Get, "Delete": h.Delete, "UpdateScope": h.UpdateScope}
				r := httptest.NewRequest("POST", "/", strings.NewReader(`{`))
				r.SetPathValue("id", "bad")
				w := httptest.NewRecorder()
				handlers[method](w, r)
				status := 400
				if unavailable {
					status = 503
				}
				require.Equal(t, status, w.Code)
				if unavailable {
					require.JSONEq(t, `{"error":"database unavailable"}`, w.Body.String())
				} else if method != "Create" {
					msg := "invalid id"
					if method == "UpdateScope" {
						msg = "invalid company id"
					}
					require.JSONEq(t, fmt.Sprintf(`{"error":%q}`, msg), w.Body.String())
				}
			})
		}
	}
}

func TestReadShapesAndErrors(t *testing.T) {
	c := mocks.NewMockCompany(t)
	h := &Handler{companies: c}
	c.EXPECT().List(mock.Anything).Return(nil, nil).Once()
	w := httptest.NewRecorder()
	h.List(w, httptest.NewRequest("GET", "/", nil))
	require.Equal(t, "null\n", w.Body.String())
	c.EXPECT().Ready(mock.Anything).Return(nil).Once()
	c.EXPECT().Get(mock.Anything, int64(7)).Return(dto.CompanyDetail{Company: dto.Company{ID: 7}, Scope: []dto.CompanyScopeRule{}}, nil).Once()
	r := httptest.NewRequest("GET", "/", nil)
	r.SetPathValue("id", "7")
	w = httptest.NewRecorder()
	h.Get(w, r)
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"company":{"id":7,"name":"","nkey":"","created_at":"","updated_at":""},"scope":[]}`, w.Body.String())
	c.EXPECT().Reattribute(mock.Anything).Return(nil).Once()
	w = httptest.NewRecorder()
	h.Reattribute(w, httptest.NewRequest("POST", "/", nil))
	require.JSONEq(t, `{"ok":true}`, w.Body.String())
	for _, tc := range []struct {
		err    error
		status int
	}{
		{apperrors.New(apperrors.Invalid, "bad"), 400}, {apperrors.New(apperrors.NotFound, "missing"), 404},
		{apperrors.New(apperrors.Conflict, "duplicate"), 409}, {apperrors.New(apperrors.Unavailable, "offline"), 503}, {errors.New("storage failure"), 500},
	} {
		w = httptest.NewRecorder()
		writeError(w, tc.err)
		require.Equal(t, tc.status, w.Code)
		require.JSONEq(t, fmt.Sprintf(`{"error":%q}`, tc.err.Error()), w.Body.String())
	}
}
