package tasks

import (
	"errors"
	"fmt"
	"strconv"

	taskfiles "github.com/Autumn-27/artex/builder/file/task"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	pgdb "github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/trafficruntime"
	"github.com/Autumn-27/artex/traffic"
)

type deletion struct {
	dir   string
	tasks pgdb.TaskStore
	cfg   *config.Config
}

// NewDeletion prepares the cross-storage operation without starting workers.
func NewDeletion(cfg *config.Config, dir string) component.TaskDeletion {
	return &deletion{dir: dir, tasks: pgdb.NewTaskStore(), cfg: cfg}
}

func (d *deletion) Delete(id string, opts dto.TaskDeleteOptions) (dto.TaskDeleteResult, error) {
	result := dto.TaskDeleteResult{Deleted: id}
	// Resolve the recorder only after the runtime has drained this task.
	runtime, err := trafficruntime.Lookup(d.cfg)
	if err != nil {
		return result, err
	}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return result, err
	}
	registered, err := d.tasks.GetTask(n)
	if err != nil {
		return result, err
	}
	if registered == nil {
		return result, nil
	}

	var fileStage *taskfiles.DeleteStage
	if opts.DeleteFiles {
		fileStage, err = taskfiles.StageDelete(d.dir, id, registered.ExplorationID)
		if err != nil {
			return result, err
		}
		result.FilesDeleted = fileStage.Deleted()
	}

	var trafficStage *traffic.HostDeleteStage
	var prepare func(pgdb.TaskDeletePreparation) error
	if opts.DeleteTraffic && runtime.Recorder != nil {
		prepare = func(p pgdb.TaskDeletePreparation) error {
			if len(p.TrafficHosts) == 0 {
				return nil
			}
			trafficStage, err = runtime.Recorder.StageDeleteHostsExact(p.TrafficHosts)
			if err != nil {
				return err
			}
			result.TrafficDeleted = trafficStage.Deleted()
			return nil
		}
	}

	dbResult, err := d.tasks.DeleteTaskCascadePrepared(
		n, opts.DeleteAssets, opts.DeleteFindings, opts.DeleteLLMRecords, prepare,
	)
	if err != nil {
		return result, rollbackTaskDelete(err, trafficStage, fileStage)
	}
	result.AssetsDeleted = dbResult.AssetsDeleted
	result.AssetsDetached = dbResult.AssetsDetached
	result.FindingsDeleted = dbResult.FindingsDeleted
	result.LLMRecordsDeleted = dbResult.LLMRecordsDeleted

	// PostgreSQL is now authoritative: finalize the staged external deletion and
	// let the caller forget the live task even if a final purge reports an error. Errors are
	// typed so the HTTP layer can still tear down the task runtime instead of
	// incorrectly reviving a task whose database row is already gone.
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
		return result, &apperrors.TaskDeleteCommittedError{Cause: err}
	}
	return result, nil
}

func rollbackTaskDelete(cause error, trafficStage *traffic.HostDeleteStage, fileStage *taskfiles.DeleteStage) error {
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
