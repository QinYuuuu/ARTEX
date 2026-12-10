package errors

import "errors"

// ErrSkillSyncBusy is shared without depending on a component implementation.
var ErrSkillSyncBusy = errors.New("Skill Git 同步正在进行")
