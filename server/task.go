package server

import (
	"github.com/Autumn-27/artex/common/dto"
	pgdb "github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/guard"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

// Task is the execution handle retained by the server during migration. Its
// creation-time values are separate from the storage, guard and runtime owners.
type Task struct {
	dto.TaskInfo
	Store pgdb.ExplorationStore `json:"-"`
	Guard *guard.Guard          `json:"-"`
	state taskruntime.State
}
