package tasks

import (
	"context"
	"errors"
	"strconv"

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

// Delete releases the barrier on pre-commit failures only. A cleanup warning
// still requires removing the task and stopping its execution.
func (s *service) Delete(ctx context.Context, id string, opts dto.TaskDeleteOptions) (dto.TaskDeleteResult, error) {
	if !s.registry.BeginDelete(id) {
		return dto.TaskDeleteResult{}, apperrors.New(apperrors.Conflict, "任务正在删除")
	}
	committed := false
	defer func() {
		if !committed {
			s.registry.AbortDelete(id)
		}
	}()

	if err := s.registry.DrainTask(ctx, id, "任务仍有运行中的 Agent，删除已取消"); err != nil {
		return dto.TaskDeleteResult{}, apperrors.New(apperrors.Conflict, err.Error())
	}
	result, err := s.deletion.Delete(id, opts)
	if err != nil {
		var cleanup *apperrors.TaskDeleteCommittedError
		if !errors.As(err, &cleanup) {
			return dto.TaskDeleteResult{}, err
		}
		result.CleanupWarning = err.Error()
	}
	// A failed final purge cannot undo the database commit. Do not reopen
	// execution even if the subsequent teardown fails.
	committed = true
	numericID, _ := strconv.ParseInt(id, 10, 64)
	s.registry.Forget(id, numericID)
	s.registry.StopExecution(id)
	return result, nil
}
