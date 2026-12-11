package tasks

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/require"
)

func TestSetActiveProtocol(t *testing.T) {
	for _, tc := range []struct {
		name, body, id, response string
		status                   int
		decodeError, missing     bool
	}{
		{name: "success", body: `{"id":"7"}`, id: "7", status: 200, response: `{"active":"7"}`},
		{name: "single decode", body: `{"id":"7","unknown":true} {}`, id: "7", status: 200, response: `{"active":"7"}`},
		{name: "exact ID", body: `{"id":" 7 "}`, id: " 7 ", missing: true, status: 404, response: `{"error":"task not found"}`},
		{name: "missing ID", body: `{}`, missing: true, status: 404, response: `{"error":"task not found"}`},
		{name: "null", body: `null`, missing: true, status: 404, response: `{"error":"task not found"}`},
		{name: "invalid JSON", body: `{`, decodeError: true, status: 400, response: `{"error":"unexpected EOF"}`},
		{name: "empty body", body: ``, decodeError: true, status: 400, response: `{"error":"EOF"}`},
		{name: "wrong type", body: `{"id":7}`, decodeError: true, status: 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := mockcomponent.NewMockTasks(t)
			r := httptest.NewRequest(http.MethodPost, "/api/active", strings.NewReader(tc.body))
			if !tc.decodeError {
				var err error
				if tc.missing {
					err = apperrors.New(apperrors.NotFound, "task not found")
				}
				c.EXPECT().SetActive(r.Context(), tc.id).Return(err).Once()
			}
			w := httptest.NewRecorder()
			(&Handler{tasks: c}).SetActive(w, r)
			require.Equal(t, tc.status, w.Code, w.Body.String())
			require.Equal(t, "application/json", w.Header().Get("Content-Type"))
			if tc.response != "" {
				require.JSONEq(t, tc.response, w.Body.String())
			}
		})
	}
}
