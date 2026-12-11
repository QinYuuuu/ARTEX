package exploration

import (
	"errors"
	"net/http/httptest"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/require"
)

func TestNewMainSessionProtocol(t *testing.T) {
	for _, tc := range []struct {
		name string
		task string
		err  error
		code int
		body string
	}{
		{"active", "active", nil, 200, `{"seq":3,"created_at":"2026-12-11T09:10:11+08:00","current":3}`},
		{"default", "", nil, 200, `{"seq":3,"created_at":"2026-12-11T09:10:11+08:00","current":3}`},
		{"missing", "missing", apperrors.New(apperrors.NotFound, "task not found"), 404, `{"error":"task not found"}`},
		{"deleting", "7", apperrors.New(apperrors.Conflict, "任务正在删除，无法新建会话"), 409, `{"error":"任务正在删除，无法新建会话"}`},
		{"store failure", "7", errors.New("session insert failed"), 500, `{"error":"session insert failed"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			queries := mockcomponent.NewMockExploration(t)
			h := &Handler{queries: queries}
			r := httptest.NewRequest("POST", "/api/exploration/main-session/new?task="+tc.task, nil).WithContext(t.Context())
			queries.EXPECT().NewMainSession(r.Context(), tc.task).Return(dto.ExplorationNewMainSession{Seq: 3, CreatedAt: "2026-12-11T09:10:11+08:00", Current: 3}, tc.err).Once()
			w := httptest.NewRecorder()
			h.NewMainSession(w, r)
			require.Equal(t, tc.code, w.Code)
			require.JSONEq(t, tc.body, w.Body.String())
			require.Equal(t, "application/json", w.Header().Get("Content-Type"))
		})
	}
}
