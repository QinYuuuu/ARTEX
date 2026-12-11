package tasks

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/require"
)

func TestReportProtocol(t *testing.T) {
	const markdown = "# 报告\n\n- 任务目标：示例\n"
	for _, tc := range []struct {
		name, query, id string
		err             error
		status          int
	}{
		{name: "default", status: 200},
		{name: "active", query: "?task=active", id: "active", status: 200},
		{name: "explicit", query: "?task=7", id: "7", status: 200},
		{name: "first value", query: "?task=7&task=8", id: "7", status: 200},
		{name: "exact ID", query: "?task=%207%20", id: " 7 ", err: apperrors.New(apperrors.NotFound, "no active task"), status: 404},
		{name: "missing active", err: apperrors.New(apperrors.NotFound, "no active task"), status: 404},
		{name: "unexpected failure", err: errors.New("report unavailable"), status: 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := mockcomponent.NewMockTasks(t)
			r := httptest.NewRequest(http.MethodGet, "/api/report"+tc.query, nil)
			c.EXPECT().Report(r.Context(), tc.id).Return(markdown, tc.err).Once()
			w := httptest.NewRecorder()
			(&Handler{tasks: c}).GetReport(w, r)
			require.Equal(t, tc.status, w.Code, w.Body.String())
			if tc.err == nil {
				require.Equal(t, "text/markdown; charset=utf-8", w.Header().Get("Content-Type"))
				require.Empty(t, w.Header().Get("Content-Disposition"))
				require.Equal(t, markdown, w.Body.String())
			} else {
				require.Equal(t, "application/json", w.Header().Get("Content-Type"))
				if tc.status == 404 {
					require.JSONEq(t, `{"error":"no active task"}`, w.Body.String())
				}
			}
		})
	}
}
