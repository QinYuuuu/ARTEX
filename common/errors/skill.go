package errors

import "errors"

// ErrSkillSyncBusy is shared without depending on a component implementation.
var ErrSkillSyncBusy = errors.New("Skill Git 同步正在进行")

// Skill writes retain the management API messages. Agent tools translate
// these specific failures without matching text or filesystem errors.
var (
	ErrSkillName        = New(Invalid, "invalid skill name")
	ErrSkillCreateName  = New(Invalid, "skill name must be 1-64 lowercase alphanumeric/hyphen characters, not starting/ending/doubling hyphens")
	ErrSkillDescription = New(Invalid, "description is required")
	ErrSkillExists      = New(Conflict, "skill already exists")
)
