package tasks

import (
	"net/http"
	"net/http/httptest"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

func TestAuditProtocol(t *testing.T) {
	for _, tc := range []struct {
		name, query, id, body string
		audit                 *dto.TaskAudit
	}{
		{name: "no active task", body: `[]`},
		{name: "missing explicit task", query: "?task=missing", id: "missing", body: `[]`},
		{name: "exact ID", query: "?task=%207%20", id: " 7 ", body: `[]`},
		{name: "empty audit", query: "?task=active", id: "active", audit: &dto.TaskAudit{Entries: []dto.TaskAuditEntry{}, Attributions: map[string]int{}}, body: `{"entries":[],"attributions":{}}`},
		{
			name: "entries and first query value", query: "?task=7&task=8", id: "7",
			audit: &dto.TaskAudit{
				Entries: []dto.TaskAuditEntry{
					{TS: 1700000000, Tool: "Read", Action: "allow"},
					{TS: 1700000001, Tool: "Bash", Action: "block", Reason: "需要审批", Command: "printf audit"},
				},
				Attributions: map[string]int{"ok": 2, "error": 1},
			},
			body: `{"entries":[{"ts":1700000000,"tool":"Read","action":"allow"},{"ts":1700000001,"tool":"Bash","action":"block","reason":"需要审批","command":"printf audit"}],"attributions":{"ok":2,"error":1}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := mockcomponent.NewMockTasks(t)
			r := httptest.NewRequest(http.MethodGet, "/api/audit"+tc.query, nil)
			c.EXPECT().Audit(r.Context(), tc.id).Return(tc.audit).Once()
			w := httptest.NewRecorder()
			(&Handler{tasks: c}).GetAudit(w, r)
			require.Equal(t, http.StatusOK, w.Code)
			require.Equal(t, "application/json", w.Header().Get("Content-Type"))
			require.JSONEq(t, tc.body, w.Body.String())
		})
	}
}
