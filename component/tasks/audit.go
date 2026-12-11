package tasks

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
)

// Audit returns nil when the selected task does not exist.
func (s *service) Audit(ctx context.Context, id string) *dto.TaskAudit {
	task, ok := s.runtime.ResolveAuditTask(id)
	if !ok {
		return nil
	}
	// Both reads stay bound to the same task, even if the active task changes.
	return &dto.TaskAudit{Entries: task.Audit(), Attributions: task.Attributions()}
}
