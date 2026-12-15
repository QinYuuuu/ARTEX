package tasks

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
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
	if err := s.normalizeCreate(&in); err != nil {
		return nil, err
	}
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

	created, err := s.createAndLaunch(in, nil)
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
	task := fromSnapshot(created.Snapshot())
	return &task, nil
}

// Spawn preserves tool-specific validation order and parent profile inheritance.
// An inherited profile is copied as-is, even when it is no longer available.
func (s *service) Spawn(_ context.Context, spawn dto.TaskSpawn) (string, error) {
	if strings.TrimSpace(spawn.Goal) == "" {
		return "", apperrors.New(apperrors.Invalid, "goal 为必填")
	}
	in := dto.TaskCreate{
		Description:          spawn.Description,
		Goal:                 spawn.Goal,
		SourceTaskIDs:        spawn.SourceTaskIDs,
		TimeoutSeconds:       spawn.TimeoutSeconds,
		PlanHeartbeatSeconds: spawn.PlanHeartbeatSeconds,
		SeedFirstIntent:      &spawn.SeedFirstIntent,
	}
	if err := s.normalizeCreate(&in); err != nil {
		return "", err
	}
	if id := spawn.LLMProfileID; id > 0 {
		if _, ok := s.providers.LoadProfileConfig(id); !ok {
			return "", apperrors.New(apperrors.Invalid, fmt.Sprintf("LLM 配置 #%d 不存在或未设置 API Key", id))
		}
		in.LLMProfileIDs = []int64{id}
	} else if spawn.ParentRef != "" {
		if state, ok := s.registry.TaskLLMState(spawn.ParentRef); ok && state.ProfileID != nil {
			in.LLMProfileIDs = []int64{*state.ProfileID}
		}
	}
	created, err := s.createAndLaunch(in, &spawn.ParentRef)
	if err != nil {
		return "", err
	}
	return created.Info().ID, nil
}

func (s *service) normalizeCreate(in *dto.TaskCreate) error {
	if strings.TrimSpace(in.Description) == "" {
		in.Description = "未命名任务"
	}
	if in.TimeoutSeconds < 0 {
		in.TimeoutSeconds = 0
	}
	if len(in.SourceTaskIDs) > db.MaxTaskSourceCount {
		return apperrors.New(apperrors.Invalid, fmt.Sprintf("关联任务最多选择 %d 个", db.MaxTaskSourceCount))
	}
	sourceIDs := make([]string, 0, len(in.SourceTaskIDs))
	seenSources := map[int64]bool{}
	for _, raw := range in.SourceTaskIDs {
		id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil || id <= 0 || seenSources[id] {
			return apperrors.New(apperrors.Invalid, "关联任务 id 无效或重复")
		}
		if !s.registry.Exists(strconv.FormatInt(id, 10)) {
			return apperrors.New(apperrors.Invalid, fmt.Sprintf("关联任务 #%d 不存在", id))
		}
		seenSources[id] = true
		sourceIDs = append(sourceIDs, strconv.FormatInt(id, 10))
	}
	in.SourceTaskIDs = sourceIDs
	return nil
}

// A non-nil parent marks a tool request, including a spawn with no parent.
// Publication is the commit point. Later failures must not prompt a retry
// that would create a second task.
func (s *service) createAndLaunch(in dto.TaskCreate, parent *string) (taskruntime.CreatedTask, error) {
	var ref string
	if parent != nil {
		ref = *parent
	}
	options := createOptions(in)
	created, err := s.registry.CommitCreation(len(in.CompanyIDs) > 0, func() (dto.TaskInitialState, error) {
		row, err := s.tasks.CreateTaskWithOptions(in.Description, in.Goal, options)
		if err != nil {
			return dto.TaskInitialState{}, err
		}
		initial := taskInitialState(row)
		// Publish the parent before the best-effort reference write below.
		if ref != "" {
			initial.Info.ParentRef = ref
		}
		return initial, nil
	})
	if err != nil {
		return nil, err
	}
	id := created.Info().ID
	if parent == nil {
		log.Printf("[task] 新建任务 #%s «%s» 目标: %s", id, in.Description, in.Goal)
	} else if ref != "" {
		if numeric, err := strconv.ParseInt(id, 10, 64); err == nil {
			_ = s.tasks.SetParentRef(numeric, ref)
		}
	}

	release, ok := created.BeginOperation()
	if !ok {
		return created, nil
	}
	// Finish preparation before entering the scheduler, which acquires its
	// own operation slot under the concurrency lock.
	func() {
		defer release()
		s.prepare(created.Info(), in.Description+" "+in.Goal, in.SeedFirstIntent != nil && *in.SeedFirstIntent)
	}()
	if _, err := created.Admit("bootstrap"); err != nil {
		log.Printf("[concurrency] task %s 启动失败: %v", id, err)
	}
	return created, nil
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

// Preserve the original source order and nil lists when building store options.
func createOptions(in dto.TaskCreate) db.TaskCreateOptions {
	var sources []int64
	if len(in.SourceTaskIDs) > 0 {
		sources = make([]int64, 0, len(in.SourceTaskIDs))
		for _, raw := range in.SourceTaskIDs {
			if id, err := strconv.ParseInt(raw, 10, 64); err == nil {
				sources = append(sources, id)
			}
		}
	}
	var rules []db.TaskInterceptRuleInput
	for _, rule := range in.InterceptRules {
		rules = append(rules, db.TaskInterceptRuleInput(rule))
	}
	return db.TaskCreateOptions{
		Name:                 in.Name,
		CategoryID:           in.CategoryID,
		SourceTaskIDs:        sources,
		CompanyIDs:           in.CompanyIDs,
		LLMProfileIDs:        in.LLMProfileIDs,
		TimeoutSeconds:       in.TimeoutSeconds,
		PlanHeartbeatSeconds: in.PlanHeartbeatSeconds,
		CoverageEnabled:      in.CoverageEnabled,
		InterceptRules:       rules,
	}
}
