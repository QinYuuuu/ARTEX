// Package component defines application component contracts.
package component

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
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

// Statistics combines live and archived data for global reports.
type Statistics interface {
	UsageByProfile() ([]db.ProfileUsage, error)
	UsageDaily(days int) ([]db.ProfileDayUsage, error)
	SkillStats() ([]db.SkillStat, error)
	MissingSkillStats(limit int) ([]db.SkillStat, error)
	ToolUsageCounts() (map[string]int, error)
	FindingStats() (*db.FindingStats, error)
}
