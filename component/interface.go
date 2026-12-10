// Package component defines application component contracts.
package component

import (
	"context"

	"github.com/Autumn-27/artex/model"
)

// SkillSync manages Git-backed skill snapshots and publishes explicit changes.
type SkillSync interface {
	Run(context.Context)
	Start(context.Context) error
	Root() string
	Status() model.SkillSyncStatus
	PushChanges(context.Context, model.SkillChangeSet) (model.SkillPushResult, error)
}
