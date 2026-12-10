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

const MaxTaskCategoryNameRunes = 80

// MaxTaskCategoryBatchSize bounds one batch move so a single request cannot lock
// an unbounded number of task rows.
const MaxTaskCategoryBatchSize = 100

var (
	ErrTaskCategoryInvalid      = errors.New("invalid task category")
	ErrTaskCategoryNameConflict = errors.New("task category name already exists")
	ErrTaskCategoryNotFound     = errors.New("task category not found")
	ErrTaskCategoryTaskNotFound = errors.New("task not found")
)

// TaskCategory is a globally reusable task grouping label. TaskCount is a
// derived column, never written to the table.
type TaskCategory struct {
	bun.BaseModel `bun:"table:task_categories"`

	ID        int64     `bun:",pk,autoincrement" json:"id"`
	Name      string    `bun:",notnull" json:"name"`
	NKey      string    `bun:"nkey,notnull,unique" json:"-"`
	TaskCount int       `bun:",scanonly" json:"task_count"`
	CreatedAt time.Time `bun:",nullzero,notnull,default:current_timestamp" json:"created_at"`
	UpdatedAt time.Time `bun:",nullzero,notnull,default:current_timestamp" json:"updated_at"`
}

// taskCategoryTaskRow is the minimal tasks model used only for category
// assignment, so the wide API Task struct never has to become an ORM model.
type taskCategoryTaskRow struct {
	bun.BaseModel `bun:"table:tasks"`

	ID        int64      `bun:"id,pk"`
	DeletedAt *time.Time `bun:"deleted_at"`
}

// TaskCategoryStore owns all task category persistence. Callers receive the
// store interface instead of *DB, so the SQL and transaction details stay in
// this package.
type TaskCategoryStore interface {
	Create(ctx context.Context, name string) (*TaskCategory, error)
	List(ctx context.Context) ([]*TaskCategory, error)
	Get(ctx context.Context, id int64) (*TaskCategory, error)
	Rename(ctx context.Context, id int64, name string) (*TaskCategory, error)
	Delete(ctx context.Context, id int64) (bool, error)
	SetTask(ctx context.Context, taskID int64, categoryID *int64) (*TaskCategory, error)
	SetTasks(ctx context.Context, taskIDs []int64, categoryID *int64) ([]int64, *TaskCategory, error)
}

type taskCategoryStoreImpl struct {
	db *DB
}

var _ TaskCategoryStore = (*taskCategoryStoreImpl)(nil)

// NewTaskCategoryStoreWithDB borrows an independently owned connection.
func NewTaskCategoryStoreWithDB(db *DB) TaskCategoryStore {
	return &taskCategoryStoreImpl{db: db}
}

// NewTaskCategoryStore borrows the initialized shared connection.
func NewTaskCategoryStore() TaskCategoryStore {
	return &taskCategoryStoreImpl{db: GetDB()}
}

func (s *taskCategoryStoreImpl) core() (bun.IDB, error) {
	if s.db == nil {
		return nil, ErrDBUninitialized
	}
	return s.db.Core, nil
}

func normalizeTaskCategoryName(name string) (string, string, error) {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		return "", "", fmt.Errorf("%w: name is required", ErrTaskCategoryInvalid)
	}
	if utf8.RuneCountInString(name) > MaxTaskCategoryNameRunes {
		return "", "", fmt.Errorf("%w: name exceeds %d characters", ErrTaskCategoryInvalid, MaxTaskCategoryNameRunes)
	}
	return name, strings.ToLower(name), nil
}

func taskCategoryUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// fetchTaskCategory loads one category together with its live task count.
func fetchTaskCategory(ctx context.Context, core bun.IDB, id int64) (*TaskCategory, error) {
	category := new(TaskCategory)
	err := core.NewSelect().
		TableExpr("task_categories AS category").
		ColumnExpr("category.id").
		ColumnExpr("category.name").
		ColumnExpr("category.nkey").
		ColumnExpr("category.created_at").
		ColumnExpr("category.updated_at").
		ColumnExpr("count(task.id) FILTER (WHERE task.deleted_at IS NULL) AS task_count").
		Join("LEFT JOIN tasks AS task ON task.category_id = category.id").
		Where("category.id = ?", id).
		Group("category.id").
		Scan(ctx, category)
	if err != nil {
		return nil, err
	}
	return category, nil
}

func (s *taskCategoryStoreImpl) Create(ctx context.Context, name string) (*TaskCategory, error) {
	core, err := s.core()
	if err != nil {
		return nil, err
	}
	name, nkey, err := normalizeTaskCategoryName(name)
	if err != nil {
		return nil, err
	}
	category := &TaskCategory{Name: name, NKey: nkey}
	err = core.NewInsert().
		Model(category).
		On("CONFLICT (nkey) DO NOTHING").
		Returning("*").
		Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrTaskCategoryNameConflict
	}
	if err != nil {
		return nil, err
	}
	return category, nil
}

func (s *taskCategoryStoreImpl) List(ctx context.Context) ([]*TaskCategory, error) {
	core, err := s.core()
	if err != nil {
		return nil, err
	}
	categories := make([]*TaskCategory, 0)
	err = core.NewSelect().
		TableExpr("task_categories AS category").
		ColumnExpr("category.id").
		ColumnExpr("category.name").
		ColumnExpr("category.nkey").
		ColumnExpr("category.created_at").
		ColumnExpr("category.updated_at").
		ColumnExpr("count(task.id) FILTER (WHERE task.deleted_at IS NULL) AS task_count").
		Join("LEFT JOIN tasks AS task ON task.category_id = category.id").
		Group("category.id").
		OrderExpr("category.name, category.id").
		Scan(ctx, &categories)
	if err != nil {
		return nil, err
	}
	return categories, nil
}

func (s *taskCategoryStoreImpl) Get(ctx context.Context, id int64) (*TaskCategory, error) {
	core, err := s.core()
	if err != nil {
		return nil, err
	}
	category, err := fetchTaskCategory(ctx, core, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return category, nil
}

func (s *taskCategoryStoreImpl) Rename(ctx context.Context, id int64, name string) (*TaskCategory, error) {
	core, err := s.core()
	if err != nil {
		return nil, err
	}
	name, nkey, err := normalizeTaskCategoryName(name)
	if err != nil {
		return nil, err
	}
	result, err := core.NewUpdate().
		Model(&TaskCategory{ID: id}).
		Set("name = ?", name).
		Set("nkey = ?", nkey).
		WherePK().
		Exec(ctx)
	if err != nil {
		if taskCategoryUniqueViolation(err) {
			return nil, ErrTaskCategoryNameConflict
		}
		return nil, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return nil, err
	}
	if affected == 0 {
		return nil, ErrTaskCategoryNotFound
	}
	return fetchTaskCategory(ctx, core, id)
}

// Delete moves affected tasks to the uncategorized bucket through the
// tasks.category_id ON DELETE SET NULL foreign key.
func (s *taskCategoryStoreImpl) Delete(ctx context.Context, id int64) (bool, error) {
	core, err := s.core()
	if err != nil {
		return false, err
	}
	result, err := core.NewDelete().
		Model(&TaskCategory{ID: id}).
		WherePK().
		Exec(ctx)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	return affected > 0, err
}

// SetTask updates one live task. A nil category means uncategorized.
func (s *taskCategoryStoreImpl) SetTask(ctx context.Context, taskID int64, categoryID *int64) (*TaskCategory, error) {
	core, err := s.core()
	if err != nil {
		return nil, err
	}
	if categoryID == nil {
		result, err := core.NewUpdate().
			Model(&taskCategoryTaskRow{ID: taskID}).
			Set("category_id = NULL").
			WherePK().
			Where("deleted_at IS NULL").
			Exec(ctx)
		if err != nil {
			return nil, err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return nil, err
		}
		if affected == 0 {
			return nil, ErrTaskCategoryTaskNotFound
		}
		return nil, nil
	}
	if *categoryID <= 0 {
		return nil, fmt.Errorf("%w: category id must be positive", ErrTaskCategoryInvalid)
	}
	var category *TaskCategory
	err = s.db.RunInTx(ctx, func(ctx context.Context, op Operator) error {
		categoryExists, err := op.Core.NewSelect().
			Model(&TaskCategory{ID: *categoryID}).
			WherePK().
			Exists(ctx)
		if err != nil {
			return err
		}
		if !categoryExists {
			taskExists, err := op.Core.NewSelect().
				Model(&taskCategoryTaskRow{ID: taskID}).
				WherePK().
				Where("deleted_at IS NULL").
				Exists(ctx)
			if err != nil {
				return err
			}
			if !taskExists {
				return ErrTaskCategoryTaskNotFound
			}
			return ErrTaskCategoryNotFound
		}
		result, err := op.Core.NewUpdate().
			Model(&taskCategoryTaskRow{ID: taskID}).
			Set("category_id = ?", *categoryID).
			WherePK().
			Where("deleted_at IS NULL").
			Exec(ctx)
		if err != nil {
			return err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if affected == 0 {
			return ErrTaskCategoryTaskNotFound
		}
		category, err = fetchTaskCategory(ctx, op.Core, *categoryID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return category, nil
}

// SetTasks moves several tasks into one category (nil = uncategorized) inside a
// single transaction, so a half-applied batch is never observable. It returns
// the ids that were actually updated — ids missing from that slice were deleted
// between selection and submit — plus the refreshed category row whose task_count
// already reflects this move.
func (s *taskCategoryStoreImpl) SetTasks(ctx context.Context, taskIDs []int64, categoryID *int64) ([]int64, *TaskCategory, error) {
	if s.db == nil {
		return nil, nil, ErrDBUninitialized
	}
	if len(taskIDs) == 0 {
		return nil, nil, fmt.Errorf("%w: task ids are required", ErrTaskCategoryInvalid)
	}
	if len(taskIDs) > MaxTaskCategoryBatchSize {
		return nil, nil, fmt.Errorf("%w: at most %d tasks per request", ErrTaskCategoryInvalid, MaxTaskCategoryBatchSize)
	}
	for _, id := range taskIDs {
		if id <= 0 {
			return nil, nil, fmt.Errorf("%w: task id must be positive", ErrTaskCategoryInvalid)
		}
	}
	if categoryID != nil && *categoryID <= 0 {
		return nil, nil, fmt.Errorf("%w: category id must be positive", ErrTaskCategoryInvalid)
	}
	updated := make([]int64, 0, len(taskIDs))
	var category *TaskCategory
	err := s.db.RunInTx(ctx, func(ctx context.Context, op Operator) error {
		// Checking the category inside the transaction keeps a concurrent delete from
		// turning the UPDATE below into a foreign key violation.
		if categoryID != nil {
			exists, err := op.Core.NewSelect().
				Model(&TaskCategory{ID: *categoryID}).
				WherePK().
				Exists(ctx)
			if err != nil {
				return err
			}
			if !exists {
				return ErrTaskCategoryNotFound
			}
		}
		updated = updated[:0]
		err := op.Core.NewUpdate().
			Model((*taskCategoryTaskRow)(nil)).
			Set("category_id = ?", categoryID).
			Where("id IN (?)", bun.In(taskIDs)).
			Where("deleted_at IS NULL").
			Returning("id").
			Scan(ctx, &updated)
		if err != nil {
			return err
		}
		if categoryID != nil {
			category, err = fetchTaskCategory(ctx, op.Core, *categoryID)
			return err
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return updated, category, nil
}
