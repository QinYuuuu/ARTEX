// Package skillsync adapts the application worker for Skill management.
package skillsync

import (
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	skillsyncruntime "github.com/Autumn-27/artex/internal/runtime/skillsync"
)

var ErrBusy = apperrors.ErrSkillSyncBusy
var ErrConflict = skillsyncruntime.ErrConflict

func New(cfg *config.Config) (component.SkillSync, error) {
	return skillsyncruntime.LookupOperations(cfg)
}
