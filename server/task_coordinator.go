package server

import (
	"sync"

	"github.com/Autumn-27/artex/component"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

// TaskCoordinator owns task execution adaptation: admission and concurrency
// scheduling, the delete/drain barriers, task storage adaptation and the live
// task handles' lifecycle. It borrows the process runtime and task
// loops; it does not own request handling or tool assembly.
//
// The shared admission lock (concMu) serializes concurrency-cap decisions
// (admission + reconcile) so a scheduler tick and an HTTP settings change /
// task creation can't both count free slots off the same snapshot and
// over-promote past the limit.
type TaskCoordinator struct {
	*Runtime
	concMu     sync.Mutex
	runner     taskruntime.Runner
	reader     taskruntime.EngineReader
	finalRound taskruntime.FinalRound
	control    taskruntime.EngineControl
	goals      component.TaskGoals
	settings   component.Settings
}
