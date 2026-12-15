package task

import (
	"context"
	"strconv"

	"github.com/Autumn-27/artex/config"
)

// ArchiveLifecycle uses the same admission barrier as deletion. Only workers
// need execution resources. Queue readers can continue to use LookupArchives.
type ArchiveLifecycle interface {
	BeginArchive(string) bool
	AbortArchive(string)
	DrainArchive(context.Context, string) error
	ForgetArchived(string, int64)
	LoadRestoredTask(int64)
}

// archiveWorker is available only from a binding with execution resources.
// Read-only registries cannot use archive operations.
type archiveWorker struct{ registry *taskRegistry }

func LookupArchiveWorker(cfg *config.Config) (ArchiveLifecycle, *ArchiveSignal, error) {
	b, err := lookupBinding(cfg)
	if err != nil {
		return nil, nil, err
	}
	r := b.queries.registry
	if r.execution == nil {
		return nil, nil, errExecutionUnavailable
	}
	return archiveWorker{registry: r}, &b.archives, nil
}

func (w archiveWorker) BeginArchive(id string) bool {
	return w.registry.execution.Admission.BeginDelete(id)
}

func (w archiveWorker) AbortArchive(id string) {
	w.registry.execution.Admission.AbortDelete(id)
}

func (w archiveWorker) DrainArchive(ctx context.Context, id string) error {
	return w.registry.execution.Drain.Wait(ctx, id, "任务仍有运行中的 Agent，请先暂停后重试归档")
}

// ForgetArchived runs after the archive commits. Unlike permanent deletion,
// archiving stops execution and evicts cached agents before removing the handle.
func (w archiveWorker) ForgetArchived(id string, numericID int64) {
	w.registry.execution.Runner.StopTask(id)
	w.registry.execution.EvictAgents(id)
	w.registry.Forget(id, numericID)
}

func (w archiveWorker) LoadRestoredTask(id int64) {
	exec := w.registry.execution
	// A refresh may load several tasks. Restore barriers only for the requested
	// ID, including when a previous refresh already published its handle.
	key := strconv.FormatInt(id, 10)
	var restored Handle
	for _, t := range w.registry.LoadExisting(exec.Tasks, exec.Interceptor) {
		if t.TaskID() == key {
			restored = t
			break
		}
	}
	if restored == nil {
		restored = w.registry.exact(key)
	}
	if restored != nil {
		exec.restoreState(restored, restored.LifecycleState())
	}
}
