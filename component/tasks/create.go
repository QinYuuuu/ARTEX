package tasks

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	assetintercept "github.com/Autumn-27/artex/component/intercept/asset"
	"github.com/Autumn-27/artex/db"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
)

// Create validates profiles before source tasks, then company and rule inputs.
func (s *service) Create(_ context.Context, in dto.TaskCreate) (*dto.Task, error) {
	if len(in.LLMProfileIDs) == 0 && in.LLMProfileID != nil {
		in.LLMProfileIDs = []int64{*in.LLMProfileID}
	}
	if err := s.validateProfiles(in.LLMProfileIDs); err != nil {
		return nil, err
	}
	creation, err := taskruntime.PrepareCreation(s.registry, in)
	if err != nil {
		return nil, err
	}
	companyIDs, err := db.NormalizeTaskCompanyIDs(in.CompanyIDs)
	if err != nil {
		return nil, apperrors.New(apperrors.Invalid, fmt.Sprintf("关联企业无效：最多选择 %d 个有效企业", db.MaxTaskCompanyCount))
	}
	creation.Options.CompanyIDs = companyIDs
	rules, err := normalizeTaskInterceptRules(in.InterceptRules)
	if err != nil {
		return nil, apperrors.New(apperrors.Invalid, "任务级拦截规则无效："+err.Error())
	}
	creation.Options.InterceptRules = rules
	creation.Options.Name = strings.TrimSpace(in.Name)
	creation.Options.CategoryID = in.CategoryID
	creation.Options.LLMProfileIDs = in.LLMProfileIDs
	creation.Options.CoverageEnabled = in.CoverageEnabled

	created, err := s.registry.CreateAndLaunch(creation)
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
	task := fromSnapshot(created)
	return &task, nil
}

func normalizeTaskInterceptRules(in []dto.TaskAssetInterceptRuleInput) ([]dto.TaskAssetInterceptRuleInput, error) {
	if len(in) == 0 {
		return nil, nil
	}
	out := make([]dto.TaskAssetInterceptRuleInput, 0, len(in))
	for i := range in {
		rule, err := assetintercept.NormalizeTaskRule(in[i])
		if err != nil {
			return nil, err
		}
		out = append(out, rule)
	}
	return out, nil
}
