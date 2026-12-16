package tasks

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	taskfiles "github.com/Autumn-27/artex/builder/file/task"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	trafficruntime "github.com/Autumn-27/artex/internal/runtime/traffic"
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
	if !s.scheduler.BeginDelete(id) {
		return dto.TaskDeleteResult{}, apperrors.New(apperrors.Conflict, "任务正在删除")
	}
	committed := false
	defer func() {
		if !committed {
			s.scheduler.AbortDelete(id)
		}
	}()

	drainCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err := s.engine.DrainTask(drainCtx, id, "任务仍有运行中的 Agent，删除已取消")
	if err == nil {
		err = s.side.DrainTask(drainCtx, id)
	}
	cancel()
	if err != nil {
		return dto.TaskDeleteResult{}, apperrors.New(apperrors.Conflict, err.Error())
	}
	// Resolve the recorder only after the task has drained.
	recorder, err := s.recorder()
	if err != nil {
		return dto.TaskDeleteResult{}, err
	}
	numericID, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return dto.TaskDeleteResult{}, err
	}
	result, err := s.deleteTaskData(id, numericID, opts, recorder)
	if err != nil {
		return dto.TaskDeleteResult{}, err
	}
	committed = true
	s.registry.Forget(id, numericID)
	s.engine.StopTask(id)
	return result, nil
}

func (s *service) deleteTaskData(id string, numericID int64, opts dto.TaskDeleteOptions, recorder trafficruntime.Recorder) (dto.TaskDeleteResult, error) {
	result := dto.TaskDeleteResult{Deleted: id}
	registered, err := s.tasks.GetTask(numericID)
	if err != nil {
		return result, err
	}
	if registered == nil {
		return result, nil
	}

	var fileStage *taskfiles.DeleteStage
	if opts.DeleteFiles {
		fileStage, err = taskfiles.StageDelete(s.dataDir, id, registered.ExplorationID)
		if err != nil {
			return result, err
		}
		result.FilesDeleted = fileStage.Deleted()
	}

	var trafficStage trafficruntime.DeleteStage
	var prepare func(db.TaskDeletePreparation) error
	if opts.DeleteTraffic && recorder != nil {
		prepare = func(p db.TaskDeletePreparation) error {
			if len(p.TrafficHosts) == 0 {
				return nil
			}
			trafficStage, err = recorder.StageDeleteHostsExact(p.TrafficHosts)
			if err != nil {
				return err
			}
			result.TrafficDeleted = trafficStage.Deleted()
			return nil
		}
	}

	dbResult, err := s.tasks.DeleteTaskCascadePrepared(
		numericID, opts.DeleteAssets, opts.DeleteFindings, opts.DeleteLLMRecords, prepare,
	)
	if err != nil {
		return result, rollbackTaskDelete(err, trafficStage, fileStage)
	}
	result.AssetsDeleted = dbResult.AssetsDeleted
	result.AssetsDetached = dbResult.AssetsDetached
	result.FindingsDeleted = dbResult.FindingsDeleted
	result.LLMRecordsDeleted = dbResult.LLMRecordsDeleted

	// PostgreSQL has committed. Report purge failures without reopening the task.
	var finalizeErrs []error
	if trafficStage != nil {
		if err := trafficStage.Commit(); err != nil {
			finalizeErrs = append(finalizeErrs, fmt.Errorf("finalize traffic deletion: %w", err))
		}
	}
	if fileStage != nil {
		if err := fileStage.Commit(); err != nil {
			finalizeErrs = append(finalizeErrs, fmt.Errorf("finalize task file deletion: %w", err))
		}
	}
	if err := errors.Join(finalizeErrs...); err != nil {
		result.CleanupWarning = "task deletion committed; external cleanup incomplete: " + err.Error()
	}
	return result, nil
}

func rollbackTaskDelete(cause error, trafficStage trafficruntime.DeleteStage, fileStage *taskfiles.DeleteStage) error {
	errs := []error{cause}
	// Reverse the preparation order. Both restorations are attempted even if the
	// first one fails, and errors.Join preserves the original PostgreSQL error.
	if trafficStage != nil {
		if err := trafficStage.Rollback(); err != nil {
			errs = append(errs, fmt.Errorf("restore traffic after task delete failure: %w", err))
		}
	}
	if fileStage != nil {
		if err := fileStage.Rollback(); err != nil {
			errs = append(errs, fmt.Errorf("restore task files after task delete failure: %w", err))
		}
	}
	return errors.Join(errs...)
}
