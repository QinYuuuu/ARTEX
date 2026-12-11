package tasks

import (
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	legacy "github.com/Autumn-27/artex/internal/compat/tasks"
	"github.com/stretchr/testify/require"
)

type auditTaskStub struct {
	entries      []dto.TaskAuditEntry
	attributions map[string]int
	read         func(string)
}

func (a auditTaskStub) Audit() []dto.TaskAuditEntry {
	a.read("entries")
	return a.entries
}

func (a auditTaskStub) Attributions() map[string]int {
	a.read("attributions")
	return a.attributions
}

func TestAuditKeepsResolvedTaskAndReadOrder(t *testing.T) {
	for _, id := range []string{"", "active", "7"} {
		t.Run(id, func(t *testing.T) {
			var events []string
			active := "7"
			reader := auditTaskStub{
				entries: []dto.TaskAuditEntry{
					{TS: 20, Tool: "Read", Action: "allow"},
					{TS: 10, Tool: "Read", Action: "block", Reason: "denied"},
				},
				attributions: map[string]int{"ok": 2},
				read: func(kind string) {
					events = append(events, kind)
					active = "8"
				},
			}
			s := &service{runtime: legacy.Bindings{ResolveAuditTaskFunc: func(key string) (legacy.AuditTask, bool) {
				require.Equal(t, id, key)
				require.Equal(t, "7", active, "the task must be resolved only once")
				events = append(events, "resolve")
				return reader, true
			}}}
			out := s.Audit(t.Context(), id)
			require.Equal(t, &dto.TaskAudit{Entries: reader.entries, Attributions: reader.attributions}, out)
			require.Equal(t, []string{"resolve", "entries", "attributions"}, events)
		})
	}
}

func TestAuditMissingTask(t *testing.T) {
	for _, id := range []string{"", "active", "missing", " 7 ", "007"} {
		s := &service{runtime: legacy.Bindings{ResolveAuditTaskFunc: func(key string) (legacy.AuditTask, bool) {
			require.Equal(t, id, key)
			return nil, false
		}}}
		require.Nil(t, s.Audit(t.Context(), id))
	}
}
