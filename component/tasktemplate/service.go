// Package tasktemplate owns reusable task preset validation and results.
package tasktemplate

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/intercept"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
)

type service struct{ store db.TaskTemplateStore }

var _ component.TaskTemplates = (*service)(nil)

func New(cfg *config.Config) (component.TaskTemplates, error) {
	pg, err := legacydb.Get(cfg)
	if err != nil {
		return nil, err
	}
	s := &service{}
	if pg != nil {
		s.store = db.NewTaskTemplateStoreWithDB(pg)
	}
	return s, nil
}

func (s *service) Ready(context.Context) error {
	if s.store == nil {
		return apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
	}
	return nil
}

func classify(err error) error {
	switch {
	case errors.Is(err, db.ErrTaskTemplateInvalid):
		return apperrors.New(apperrors.Invalid, err.Error())
	case errors.Is(err, db.ErrTaskTemplateNameConflict):
		return apperrors.New(apperrors.Conflict, "模板名称已存在")
	case errors.Is(err, db.ErrTaskTemplateNotFound):
		return apperrors.New(apperrors.NotFound, "task template not found")
	default:
		return err
	}
}

func templateDTO(row *db.TaskTemplate) *dto.TaskTemplate {
	if row == nil {
		return nil
	}
	out := &dto.TaskTemplate{
		ID: row.ID, Name: row.Name, Description: row.Description, Goal: row.Goal,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
		InterceptRules: make([]dto.TaskAssetInterceptRuleInput, 0, len(row.InterceptRules)),
	}
	if row.CategoryID != nil {
		id := *row.CategoryID
		out.CategoryID = &id
	}
	for _, rule := range row.InterceptRules {
		out.InterceptRules = append(out.InterceptRules, dto.TaskAssetInterceptRuleInput(rule))
	}
	return out
}

// normalizeText preserves length validation before rule and required-field
// checks. Work on copied strings so callers' patch values remain untouched.
func normalizeText(in dto.TaskTemplatePatch) (dto.TaskTemplatePatch, error) {
	for _, field := range []struct {
		name  string
		value **string
		limit int
	}{
		{"name", &in.Name, db.MaxTaskTemplateNameRunes},
		{"description", &in.Description, db.MaxTaskTemplateTextRunes},
		{"goal", &in.Goal, db.MaxTaskTemplateTextRunes},
	} {
		if *field.value == nil {
			continue
		}
		value := strings.TrimSpace(**field.value)
		if field.name == "name" {
			value = strings.Join(strings.Fields(value), " ")
		}
		if utf8.RuneCountInString(value) > field.limit {
			return in, apperrors.New(apperrors.Invalid, fmt.Sprintf("%s 最多 %d 个字符", field.name, field.limit))
		}
		*field.value = &value
	}
	return in, nil
}

func requireText(in dto.TaskTemplatePatch) error {
	for _, field := range []struct {
		name  string
		value *string
	}{{"name", in.Name}, {"description", in.Description}, {"goal", in.Goal}} {
		if field.value != nil && *field.value == "" {
			return apperrors.New(apperrors.Invalid, "invalid task template: "+field.name+" is required")
		}
	}
	return nil
}

func normalizeRules(in []dto.TaskAssetInterceptRuleInput) ([]db.TaskInterceptRuleInput, error) {
	if len(in) == 0 {
		return nil, nil
	}
	out := make([]db.TaskInterceptRuleInput, 0, len(in))
	for _, rule := range in {
		normalized, err := intercept.NormalizeTaskAssetRule(rule)
		if err != nil {
			return nil, apperrors.New(apperrors.Invalid, "拦截/允许规则无效："+err.Error())
		}
		out = append(out, db.TaskInterceptRuleInput(normalized))
	}
	return out, nil
}

func (s *service) List(ctx context.Context) ([]dto.TaskTemplate, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	rows, err := s.store.ListTaskTemplates()
	if err != nil {
		return nil, err
	}
	out := make([]dto.TaskTemplate, 0, len(rows))
	for _, row := range rows {
		out = append(out, *templateDTO(row))
	}
	return out, nil
}

func (s *service) Create(ctx context.Context, in dto.TaskTemplateInput) (*dto.TaskTemplate, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	text, err := normalizeText(dto.TaskTemplatePatch{Name: &in.Name, Description: &in.Description, Goal: &in.Goal})
	if err != nil {
		return nil, err
	}
	rules, err := normalizeRules(in.InterceptRules)
	if err != nil {
		return nil, err
	}
	if err := requireText(text); err != nil {
		return nil, err
	}
	row, err := s.store.CreateTaskTemplate(db.TaskTemplateInput{
		Name: *text.Name, Description: *text.Description, Goal: *text.Goal,
		CategoryID: in.CategoryID, InterceptRules: rules,
	})
	if err != nil {
		return nil, classify(err)
	}
	return templateDTO(row), nil
}

func (s *service) Update(ctx context.Context, id int64, in dto.TaskTemplatePatch) (*dto.TaskTemplate, error) {
	if err := s.Ready(ctx); err != nil {
		return nil, err
	}
	in, err := normalizeText(in)
	if err != nil {
		return nil, err
	}
	if in.Name == nil && in.Description == nil && in.Goal == nil && !in.SetCategoryID && !in.SetInterceptRules {
		return nil, apperrors.New(apperrors.Invalid, "至少需要提供 name、description、goal、category_id 或 intercept_rules")
	}
	patch := db.TaskTemplatePatch{
		Name: in.Name, Description: in.Description, Goal: in.Goal,
		SetCategoryID: in.SetCategoryID, SetInterceptRules: in.SetInterceptRules,
	}
	if in.SetCategoryID {
		patch.CategoryID = in.CategoryID
	}
	if in.SetInterceptRules {
		patch.InterceptRules, err = normalizeRules(in.InterceptRules)
		if err != nil {
			return nil, err
		}
	}
	if err := requireText(in); err != nil {
		return nil, err
	}
	// Persist only supplied columns; never read/merge a full row before writing.
	row, err := s.store.PatchTaskTemplate(id, patch)
	if err != nil {
		return nil, classify(err)
	}
	return templateDTO(row), nil
}

func (s *service) Delete(ctx context.Context, id int64) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	deleted, err := s.store.DeleteTaskTemplate(id)
	if err != nil {
		return err
	}
	if !deleted {
		return apperrors.New(apperrors.NotFound, "task template not found")
	}
	return nil
}
