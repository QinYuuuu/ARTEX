package tasks

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
)

// Audit returns nil when the task or its guard is unavailable.
func (s *service) Audit(ctx context.Context, id string) *dto.TaskAudit {
	audit, ok := s.registry.AuditSnapshot(id)
	if !ok {
		return nil
	}
	return &audit
}
