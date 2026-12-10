package component

import "github.com/Autumn-27/artex/common/dto"

// SkillStatistics combines live and archived skill calls for management views.
type SkillStatistics interface {
	SkillStats() ([]dto.SkillStat, error)
	MissingSkillStats(int) ([]dto.SkillStat, error)
}
