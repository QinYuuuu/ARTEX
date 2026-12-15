package tasks

import (
	"testing"

	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

func TestAuditReturnsRegistrySnapshot(t *testing.T) {
	for _, id := range []string{"", "active", "7"} {
		t.Run(id, func(t *testing.T) {
			registry := mockruntime.NewMockTaskRegistry(t)
			want := &dto.TaskAudit{
				Entries: []dto.TaskAuditEntry{
					{TS: 20, Tool: "Read", Action: "allow"},
					{TS: 10, Tool: "Read", Action: "block", Reason: "denied"},
				},
				Attributions: map[string]int{"ok": 2},
			}
			registry.EXPECT().AuditSnapshot(id).Return(*want, true).Once()
			s := &service{registry: registry}
			require.Equal(t, want, s.Audit(t.Context(), id))
		})
	}
}

func TestAuditMissingTask(t *testing.T) {
	registry := mockruntime.NewMockTaskRegistry(t)
	s := &service{registry: registry}
	for _, id := range []string{"", "active", "missing", " 7 ", "007"} {
		registry.EXPECT().AuditSnapshot(id).Return(dto.TaskAudit{}, false).Once()
		require.Nil(t, s.Audit(t.Context(), id))
	}
}
