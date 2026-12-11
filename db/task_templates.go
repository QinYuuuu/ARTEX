package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/uptrace/bun"
)

const (
	MaxTaskTemplateNameRunes = 120
	MaxTaskTemplateTextRunes = 16000
)

var (
	ErrTaskTemplateInvalid      = errors.New("invalid task template")
	ErrTaskTemplateNameConflict = errors.New("task template name already exists")
	ErrTaskTemplateNotFound     = errors.New("task template not found")
)

// TaskTemplate is a reusable task preset (description/goal + optional category
// and task-level intercept/allow rules).
type TaskTemplate struct {
	bun.BaseModel `bun:"table:task_templates"`

	ID             int64                    `bun:",pk,autoincrement" json:"id"`
	Name           string                   `bun:",notnull" json:"name"`
	NKey           string                   `bun:"nkey,notnull,unique" json:"-"`
	Description    string                   `bun:",notnull" json:"description"`
	Goal           string                   `bun:",notnull" json:"goal"`
	CategoryID     *int64                   `bun:"category_id" json:"category_id"`
	InterceptRules []TaskInterceptRuleInput `bun:"intercept_rules,type:jsonb,notnull" json:"intercept_rules"`
	CreatedAt      time.Time                `bun:",nullzero,notnull,default:current_timestamp" json:"created_at"`
	UpdatedAt      time.Time                `bun:",nullzero,notnull,default:current_timestamp" json:"updated_at"`
}

var _ bun.AfterScanRowHook = (*TaskTemplate)(nil)

// AfterScanRow preserves the API's empty-array representation for legacy JSON null.
func (t *TaskTemplate) AfterScanRow(context.Context) error {
	if t.InterceptRules == nil {
		t.InterceptRules = []TaskInterceptRuleInput{}
	}
	return nil
}

// TaskTemplateInput is the create/update payload after normalization.
type TaskTemplateInput struct {
	Name           string
	Description    string
	Goal           string
	CategoryID     *int64
	InterceptRules []TaskInterceptRuleInput
}

// TaskTemplatePatch changes only fields flagged as set. Name/Description/Goal use
// non-nil pointers; CategoryID/InterceptRules use explicit Set flags (so a nil
// CategoryID can mean "clear" when SetCategoryID is true).
type TaskTemplatePatch struct {
	Name              *string
	Description       *string
	Goal              *string
	CategoryID        *int64
	SetCategoryID     bool
	InterceptRules    []TaskInterceptRuleInput
	SetInterceptRules bool
}

// TaskTemplateStore owns reusable task template persistence. It borrows the
// application's PostgreSQL connection; the application owns its lifecycle.
type TaskTemplateStore interface {
	CreateTaskTemplate(in TaskTemplateInput) (*TaskTemplate, error)
	ListTaskTemplates() ([]*TaskTemplate, error)
	GetTaskTemplate(id int64) (*TaskTemplate, error)
	UpdateTaskTemplate(id int64, in TaskTemplateInput) (*TaskTemplate, error)
	PatchTaskTemplate(id int64, patch TaskTemplatePatch) (*TaskTemplate, error)
	DeleteTaskTemplate(id int64) (bool, error)
}

type taskTemplateStoreImpl struct {
	db *DB
}

var _ TaskTemplateStore = (*taskTemplateStoreImpl)(nil)

// NewTaskTemplateStore borrows the initialized shared connection.
func NewTaskTemplateStore() TaskTemplateStore {
	pg := GetDB()
	if pg == nil {
		return nil
	}
	return NewTaskTemplateStoreWithDB(pg)
}

// NewTaskTemplateStoreWithDB borrows an independently owned connection without
// opening another pool or initializing schema.
func NewTaskTemplateStoreWithDB(db *DB) TaskTemplateStore {
	return &taskTemplateStoreImpl{db: db}
}

func (s *taskTemplateStoreImpl) core() (bun.IDB, error) {
	if s.db == nil || s.db.Core == nil {
		return nil, ErrDBUninitialized
	}
	return s.db.Core, nil
}

// taskTemplateName normalizes display whitespace while preserving the user's case.
func taskTemplateName(name string) string { return strings.Join(strings.Fields(name), " ") }

// taskTemplateNKey is the case-insensitive identity used by the unique index.
func taskTemplateNKey(name string) string { return strings.ToLower(taskTemplateName(name)) }

func normalizeTaskTemplateInput(in TaskTemplateInput) (TaskTemplateInput, string, error) {
	in.Name = taskTemplateName(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	in.Goal = strings.TrimSpace(in.Goal)
	switch {
	case in.Name == "":
		return in, "", fmt.Errorf("%w: name is required", ErrTaskTemplateInvalid)
	case utf8.RuneCountInString(in.Name) > MaxTaskTemplateNameRunes:
		return in, "", fmt.Errorf("%w: name exceeds %d characters", ErrTaskTemplateInvalid, MaxTaskTemplateNameRunes)
	case in.Description == "":
		return in, "", fmt.Errorf("%w: description is required", ErrTaskTemplateInvalid)
	case utf8.RuneCountInString(in.Description) > MaxTaskTemplateTextRunes:
		return in, "", fmt.Errorf("%w: description exceeds %d characters", ErrTaskTemplateInvalid, MaxTaskTemplateTextRunes)
	case in.Goal == "":
		return in, "", fmt.Errorf("%w: goal is required", ErrTaskTemplateInvalid)
	case utf8.RuneCountInString(in.Goal) > MaxTaskTemplateTextRunes:
		return in, "", fmt.Errorf("%w: goal exceeds %d characters", ErrTaskTemplateInvalid, MaxTaskTemplateTextRunes)
	}
	return in, taskTemplateNKey(in.Name), nil
}

func normalizeTaskTemplatePatch(patch TaskTemplatePatch) (TaskTemplatePatch, *string, error) {
	if patch.Name == nil && patch.Description == nil && patch.Goal == nil && !patch.SetCategoryID && !patch.SetInterceptRules {
		return patch, nil, fmt.Errorf("%w: no fields supplied", ErrTaskTemplateInvalid)
	}
	var nkey *string
	if patch.Name != nil {
		name := taskTemplateName(*patch.Name)
		if name == "" {
			return patch, nil, fmt.Errorf("%w: name is required", ErrTaskTemplateInvalid)
		}
		if utf8.RuneCountInString(name) > MaxTaskTemplateNameRunes {
			return patch, nil, fmt.Errorf("%w: name exceeds %d characters", ErrTaskTemplateInvalid, MaxTaskTemplateNameRunes)
		}
		key := taskTemplateNKey(name)
		patch.Name = &name
		nkey = &key
	}
	if patch.Description != nil {
		description := strings.TrimSpace(*patch.Description)
		if description == "" {
			return patch, nil, fmt.Errorf("%w: description is required", ErrTaskTemplateInvalid)
		}
		if utf8.RuneCountInString(description) > MaxTaskTemplateTextRunes {
			return patch, nil, fmt.Errorf("%w: description exceeds %d characters", ErrTaskTemplateInvalid, MaxTaskTemplateTextRunes)
		}
		patch.Description = &description
	}
	if patch.Goal != nil {
		goal := strings.TrimSpace(*patch.Goal)
		if goal == "" {
			return patch, nil, fmt.Errorf("%w: goal is required", ErrTaskTemplateInvalid)
		}
		if utf8.RuneCountInString(goal) > MaxTaskTemplateTextRunes {
			return patch, nil, fmt.Errorf("%w: goal exceeds %d characters", ErrTaskTemplateInvalid, MaxTaskTemplateTextRunes)
		}
		patch.Goal = &goal
	}
	return patch, nkey, nil
}

func taskTemplateUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// CreateTaskTemplate inserts one globally reusable preset.
func (s *taskTemplateStoreImpl) CreateTaskTemplate(in TaskTemplateInput) (*TaskTemplate, error) {
	core, err := s.core()
	if err != nil {
		return nil, err
	}
	in, nkey, err := normalizeTaskTemplateInput(in)
	if err != nil {
		return nil, err
	}
	if in.InterceptRules == nil {
		in.InterceptRules = []TaskInterceptRuleInput{}
	}
	template := &TaskTemplate{
		Name: in.Name, NKey: nkey, Description: in.Description, Goal: in.Goal,
		CategoryID: in.CategoryID, InterceptRules: in.InterceptRules,
	}
	err = core.NewInsert().Model(template).
		On("CONFLICT (nkey) DO NOTHING").Returning("*").Scan(context.Background())
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrTaskTemplateNameConflict
	}
	if err != nil {
		return nil, err
	}
	return template, nil
}

// ListTaskTemplates returns the most recently maintained templates first.
func (s *taskTemplateStoreImpl) ListTaskTemplates() ([]*TaskTemplate, error) {
	core, err := s.core()
	if err != nil {
		return nil, err
	}
	templates := make([]*TaskTemplate, 0)
	err = core.NewSelect().Model(&templates).
		Order("updated_at DESC", "id DESC").Scan(context.Background())
	if err != nil {
		return nil, err
	}
	return templates, nil
}

// GetTaskTemplate returns nil when id does not exist.
func (s *taskTemplateStoreImpl) GetTaskTemplate(id int64) (*TaskTemplate, error) {
	core, err := s.core()
	if err != nil {
		return nil, err
	}
	template := &TaskTemplate{ID: id}
	err = core.NewSelect().Model(template).WherePK().Scan(context.Background())
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return template, nil
}

// UpdateTaskTemplate replaces the text fields of one preset.
func (s *taskTemplateStoreImpl) UpdateTaskTemplate(id int64, in TaskTemplateInput) (*TaskTemplate, error) {
	if _, err := s.core(); err != nil {
		return nil, err
	}
	in, _, err := normalizeTaskTemplateInput(in)
	if err != nil {
		return nil, err
	}
	return s.PatchTaskTemplate(id, TaskTemplatePatch{
		Name: &in.Name, Description: &in.Description, Goal: &in.Goal,
	})
}

// PatchTaskTemplate updates only supplied columns in one statement, so
// concurrent disjoint patches cannot overwrite each other's changes.
func (s *taskTemplateStoreImpl) PatchTaskTemplate(id int64, patch TaskTemplatePatch) (*TaskTemplate, error) {
	core, err := s.core()
	if err != nil {
		return nil, err
	}
	patch, nkey, err := normalizeTaskTemplatePatch(patch)
	if err != nil {
		return nil, err
	}
	template := &TaskTemplate{ID: id}
	columns := make([]string, 0, 6)
	if patch.Name != nil {
		template.Name, template.NKey = *patch.Name, *nkey
		columns = append(columns, "name", "nkey")
	}
	if patch.Description != nil {
		template.Description = *patch.Description
		columns = append(columns, "description")
	}
	if patch.Goal != nil {
		template.Goal = *patch.Goal
		columns = append(columns, "goal")
	}
	if patch.SetCategoryID {
		template.CategoryID = patch.CategoryID
		columns = append(columns, "category_id")
	}
	if patch.SetInterceptRules {
		template.InterceptRules = patch.InterceptRules
		if template.InterceptRules == nil {
			template.InterceptRules = []TaskInterceptRuleInput{}
		}
		columns = append(columns, "intercept_rules")
	}
	err = core.NewUpdate().Model(template).Column(columns...).WherePK().
		Returning("*").Scan(context.Background())
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrTaskTemplateNotFound
	}
	if taskTemplateUniqueViolation(err) {
		return nil, ErrTaskTemplateNameConflict
	}
	if err != nil {
		return nil, err
	}
	return template, nil
}

// DeleteTaskTemplate deletes one preset and reports whether it existed.
func (s *taskTemplateStoreImpl) DeleteTaskTemplate(id int64) (bool, error) {
	core, err := s.core()
	if err != nil {
		return false, err
	}
	result, err := core.NewDelete().Model(&TaskTemplate{ID: id}).WherePK().Exec(context.Background())
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}
