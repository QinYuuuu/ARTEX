package server

import (
	"sync"

	"github.com/Autumn-27/artex/component"
)

// TaskCoordinator owns task execution adaptation: admission and concurrency
// scheduling, the delete/drain barriers, task storage adaptation and the live
// task handles' lifecycle. It borrows the process runtime and the execution
// engine; it does not own request handling or tool assembly.
//
// The shared admission lock (concMu) serializes concurrency-cap decisions
// (admission + reconcile) so a scheduler tick and an HTTP settings change /
// task creation can't both count free slots off the same snapshot and
// over-promote past the limit.
type TaskCoordinator struct {
	*Runtime
	concMu   sync.Mutex
	goals    component.TaskGoals
	settings component.Settings
}
