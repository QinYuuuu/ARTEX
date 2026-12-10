// Package component defines application component contracts.
package component

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
)

// SkillSync manages Git-backed skill snapshots and publishes explicit changes.
type SkillSync interface {
	Run(context.Context)
	Start(context.Context) error
	Root() string
	Status() dto.SkillSyncStatus
	PushChanges(context.Context, dto.SkillChangeSet) (dto.SkillPushResult, error)
}

// Release shares the latest-version cache between checking and installation.
type Release interface {
	Latest(context.Context, string, bool) (*dto.Release, error)
	Check(context.Context, dto.UpdateCheckInput, bool) dto.UpdateCheckResult
}
