package tasks

import (
	"context"

	apperrors "github.com/Autumn-27/artex/common/errors"
)

func (s *service) SetActive(ctx context.Context, id string) error {
	if !s.registry.SelectActive(id) {
		return apperrors.New(apperrors.NotFound, "task not found")
	}
	// Selection precedes execution. Queued tasks remain available for viewing
	// while the scheduler retains responsibility for admitting them.
	if queued, exists := s.registry.TaskQueued(id); exists && !queued {
		s.registry.RunTask(id)
	}
	return nil
}
