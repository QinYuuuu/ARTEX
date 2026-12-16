// Package finding defines task ownership and inherited read access.
package finding

import (
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
)

// Provenance checks direct ownership and inherited read access for both API and host tools.
func Provenance(task dto.ExplorationTask, owner *int64) (string, bool, bool) {
	if owner == nil {
		return "", false, false
	}
	id, err := strconv.ParseInt(task.ID, 10, 64)
	if err != nil {
		return "", false, false
	}
	if id == *owner {
		return "", false, true
	}
	for _, source := range task.SourceTaskIDs {
		if source == *owner {
			return strconv.FormatInt(source, 10), true, true
		}
	}
	return "", false, false
}

func CheckTrafficAccess(task dto.ExplorationTask, owner *int64, write bool) error {
	_, inherited, allowed := Provenance(task, owner)
	if !allowed {
		return apperrors.New(apperrors.NotFound, "finding not available in task context")
	}
	if write && inherited {
		return apperrors.New(apperrors.Forbidden, "继承漏洞只读，请在来源任务中修改")
	}
	return nil
}
