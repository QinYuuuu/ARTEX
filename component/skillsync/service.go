// Package skillsync adapts the application worker for Skill management.
package skillsync

import (
	"context"

	"github.com/Autumn-27/artex/common/dto"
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

type source struct{ ops skillsyncruntime.Operations }

func NewSource(cfg *config.Config) (component.SkillSource, error) {
	ops, err := skillsyncruntime.LookupOperations(cfg)
	if err != nil {
		return nil, err
	}
	return source{ops}, nil
}

func (s source) Root() string { return s.ops.Root() }
func (s source) Status() (dto.SkillSyncStatus, bool) {
	if !s.ops.Available() {
		return dto.SkillSyncStatus{}, false
	}
	return s.ops.Status(), true
}

// The bound worker owns the lifetime after admission.
func (s source) Start() error { return s.ops.Start(context.Background()) }
