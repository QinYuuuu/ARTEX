package task

import "github.com/Autumn-27/artex/common/dto"

// TaskRegistry exposes live task operations without granting components
// access to task handles or registry locks.
type TaskRegistry interface {
	// Exact task IDs only.
	Exists(string) bool
	TaskQueued(string) (queued, exists bool)
	ExplorationID(string) (int64, bool)
	TaskSources(string) []int64
	WorkContext(string) (dto.TaskWorkContext, bool)

	ActiveID() string
	// These snapshots also accept "" and "active" for the selected task.
	ReportSource(string) (dto.TaskReportSource, bool)
	ResolveExplorationTask(string) (dto.ExplorationTask, bool)
	AuditSnapshot(string) (dto.TaskAudit, bool)

	Notify(string)
	SelectActive(string) bool
	CommitMetadata(string, func() (*dto.TaskMetadata, error)) (published bool, err error)
	CommitCategoryAssignment(*int64, func() ([]string, string, error)) error
}

var _ TaskRegistry = (*Registry)(nil)
