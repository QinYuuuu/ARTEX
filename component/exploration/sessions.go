package exploration

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
)

// NewMainSession advances only the conversation segment, preserving the task's
// exploration graph, assets and goal.
func (s *service) NewMainSession(ctx context.Context, id string) (dto.ExplorationNewMainSession, error) {
	out := dto.ExplorationNewMainSession{}
	task, ok := s.registry.ResolveExplorationTask(id)
	if !ok {
		return out, apperrors.New(apperrors.NotFound, "task not found")
	}
	if s.queries.IsDeleting(task.ID) {
		return out, apperrors.New(apperrors.Conflict, "任务正在删除，无法新建会话")
	}
	session, err := s.sessions(task.ExplorationID).NewMainSession()
	if err != nil {
		return out, err
	}
	return dto.ExplorationNewMainSession{Seq: session.Seq, CreatedAt: rfc3339(session.CreatedAt), Current: session.Seq}, nil
}
