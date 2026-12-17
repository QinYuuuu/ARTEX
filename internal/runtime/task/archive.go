package task

import (
	"context"
	"strconv"

	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/internal/runtime/internal/taskstate"
)

// The durable queue remains the source of truth.
type archiveSignal struct {
	wake chan struct{}
}

func (s *archiveSignal) NotifyWorker() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *archiveSignal) Wake() <-chan struct{} { return s.wake }

// LookupArchives pairs the live task registry with the notifier for this binding.
// Applications sharing task membership still have independent workers.
func LookupArchives(cfg *config.Config) (registry Registry, notify func(), err error) {
	b, err := lookupBinding(cfg)
	if err != nil {
		return nil, nil, err
	}
	return b.registry, b.archives.NotifyWorker, nil
}

// archiveWorker is available only from a binding with execution resources.
// Read-only registries cannot use archive operations.
type archiveWorker struct {
	registry  *taskRegistry
	scheduler *scheduler
}

func LookupArchiveWorker(cfg *config.Config) (ArchiveLifecycle, ArchiveSignal, error) {
	b, err := lookupBinding(cfg)
	if err != nil {
		return nil, nil, err
	}
	r := b.registry
	if r.execution == nil {
		return nil, nil, errExecutionUnavailable
	}
	return archiveWorker{registry: r, scheduler: r.execution.Scheduler}, &b.archives, nil
}

func (w archiveWorker) BeginArchive(id string) bool {
	return w.scheduler.BeginDelete(id)
}

func (w archiveWorker) AbortArchive(id string) {
	w.scheduler.AbortDelete(id)
}

func (w archiveWorker) DrainArchive(ctx context.Context, id string) error {
	return w.scheduler.engine.DrainTask(ctx, id, "任务仍有运行中的 Agent，请先暂停后重试归档")
}

// ForgetArchived runs after the archive commits. Unlike permanent deletion,
// archiving stops execution and evicts cached agents before removing the handle.
func (w archiveWorker) ForgetArchived(id string, numericID int64) {
	w.scheduler.engine.StopTask(id)
	w.registry.Forget(id, numericID)
}

func (w archiveWorker) LoadRestoredTask(id int64) {
	// A refresh may load several tasks. Restore barriers only for the requested
	// ID, including when a previous refresh already published its handle.
	key := strconv.FormatInt(id, 10)
	var restored taskstate.Handle
	for _, t := range w.registry.loadExisting() {
		if t.TaskID() == key {
			restored = t
			break
		}
	}
	if restored == nil {
		restored = w.registry.state().Exact(key)
	}
	if restored != nil {
		w.scheduler.engine.restoreState(restored, restored.LifecycleState())
	}
}
