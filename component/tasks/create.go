package tasks

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component/intercept"
	"github.com/Autumn-27/artex/db"
)

// Create validates a task-create request, preserves the existing ordering of
// source/company/profile/rule checks, then forwards the commit + launch sequence
// to the runtime owner so publish-before-seed ordering stays unchanged.
func (s *service) Create(ctx context.Context, in dto.TaskCreate) (*dto.Task, error) {
	if strings.TrimSpace(in.Description) == "" {
		in.Description = "未命名任务"
	}
	if len(in.LLMProfileIDs) == 0 && in.LLMProfileID != nil {
		in.LLMProfileIDs = []int64{*in.LLMProfileID}
	}
	if err := s.runtime.ValidateProfiles(in.LLMProfileIDs); err != nil {
		return nil, apperrors.New(apperrors.Invalid, err.Error())
	}
	if in.TimeoutSeconds < 0 {
		in.TimeoutSeconds = 0
	}
	if len(in.SourceTaskIDs) > db.MaxTaskSourceCount {
		return nil, apperrors.New(apperrors.Invalid, fmt.Sprintf("关联任务最多选择 %d 个", db.MaxTaskSourceCount))
	}
	sourceIDs := make([]string, 0, len(in.SourceTaskIDs))
	seenSources := map[int64]bool{}
	for _, raw := range in.SourceTaskIDs {
		id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil || id <= 0 || seenSources[id] {
			return nil, apperrors.New(apperrors.Invalid, "关联任务 id 无效或重复")
		}
		if !s.runtime.TaskExists(strconv.FormatInt(id, 10)) {
			return nil, apperrors.New(apperrors.Invalid, fmt.Sprintf("关联任务 #%d 不存在", id))
		}
		seenSources[id] = true
		sourceIDs = append(sourceIDs, strconv.FormatInt(id, 10))
	}
	in.SourceTaskIDs = sourceIDs
	companyIDs, err := db.NormalizeTaskCompanyIDs(in.CompanyIDs)
	if err != nil {
		return nil, apperrors.New(apperrors.Invalid, fmt.Sprintf("关联企业无效：最多选择 %d 个有效企业", db.MaxTaskCompanyCount))
	}
	in.CompanyIDs = companyIDs
	rules, err := normalizeTaskInterceptRules(in.InterceptRules)
	if err != nil {
		return nil, apperrors.New(apperrors.Invalid, "任务级拦截规则无效："+err.Error())
	}
	in.InterceptRules = rules
	in.Name = strings.TrimSpace(in.Name)

	out, err := s.runtime.CreateTask(ctx, in)
	if err != nil {
		switch {
		case errors.Is(err, db.ErrTaskCategoryInvalid), errors.Is(err, db.ErrTaskCategoryNotFound):
			return nil, apperrors.New(apperrors.Invalid, "任务分类不存在或无效")
		case errors.Is(err, db.ErrTaskCompanyIDsInvalid), errors.Is(err, db.ErrTaskCompanyNotFound):
			return nil, apperrors.New(apperrors.Invalid, "关联企业不存在或无效")
		default:
			return nil, err
		}
	}
	return &out, nil
}

func normalizeTaskInterceptRules(in []dto.TaskAssetInterceptRuleInput) ([]dto.TaskAssetInterceptRuleInput, error) {
	if len(in) == 0 {
		return nil, nil
	}
	out := make([]dto.TaskAssetInterceptRuleInput, 0, len(in))
	for i := range in {
		rule, err := intercept.NormalizeTaskAssetRule(in[i])
		if err != nil {
			return nil, err
		}
		out = append(out, rule)
	}
	return out, nil
}
