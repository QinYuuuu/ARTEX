package component

import (
	"context"
	"github.com/Autumn-27/artex/common/dto"
)

// Skill owns filesystem skill management and usage results.
type Skill interface {
	CheckWrite(context.Context) error
	CheckName(context.Context, string) error
	CheckFile(context.Context, string, string) error
	GitStatus(context.Context) (dto.SkillSyncStatus, error)
	GitSync(context.Context) (dto.SkillSyncStatus, error)
	List(context.Context) (dto.SkillList, error)
	Create(context.Context, dto.SkillCreate) (string, error)
	Upload(context.Context, dto.SkillUpload) (dto.SkillInstalled, error)
	Delete(context.Context, string) error
	Missing(context.Context, int) ([]dto.SkillStat, error)
	Usage(context.Context, string, int) ([]dto.SkillCall, error)
	UpdateMeta(context.Context, string, dto.SkillMeta) error
	CreateDir(context.Context, string, string) (string, error)
	ListFiles(context.Context, string) ([]string, error)
	ReadFile(context.Context, string, string) (dto.SkillFile, error)
	WriteFile(context.Context, string, string, string) error
	DeletePath(context.Context, string, string) (string, error)
}
