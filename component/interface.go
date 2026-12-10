// Package component defines application component contracts.
package component

import (
	"context"

	"github.com/Autumn-27/artex/common/contracts"
)

// SkillSync manages Git-backed skill snapshots and publishes explicit changes.
type SkillSync interface {
	Run(context.Context)
	Start(context.Context) error
	Root() string
	Status() contracts.SkillSyncStatus
	PushChanges(context.Context, contracts.SkillChangeSet) (contracts.SkillPushResult, error)
}

// Release shares the latest-version cache between checking and installation.
type Release interface {
	Latest(context.Context, string, bool) (*contracts.Release, error)
	Check(context.Context, contracts.UpdateCheckInput, bool) contracts.UpdateCheckResult
}
