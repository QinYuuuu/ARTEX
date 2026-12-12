package tasks

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/internal/taskid"
)

// PrepareDelete canonicalizes the path id before the handler decodes the
// optional cleanup body, preserving the original 400-before-decode precedence.
func (s *service) PrepareDelete(_ context.Context, id string) (string, error) {
	canonical, ok := taskid.Canonical(id)
	if !ok {
		return "", apperrors.New(apperrors.Invalid, "任务 id 无效")
	}
	return canonical, nil
}

// Delete forwards the existing delete barrier, drain, commit and teardown
// sequence to the runtime owner. It returns the committed result on success and
// a cleanup warning when PostgreSQL committed but external cleanup failed.
func (s *service) Delete(ctx context.Context, id string, opts dto.TaskDeleteOptions) (dto.TaskDeleteResult, error) {
	return s.registry.DeleteTask(ctx, id, opts)
}
