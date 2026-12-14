package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
)

// TaskStore owns task registry and related context persistence. It borrows the
// application's PostgreSQL connection; callers retain ownership of its lifecycle.
// Category, template, archive and asset stores remain separate responsibilities.
type TaskStore interface {
	ApplyTaskAdmission(id int64, status string, queued bool, mode string, preservePosition bool, expectedStatus string) (TaskAdmissionState, error)
	ApplyTaskPause(id int64) (string, error)
	EnqueueTask(id int64, mode string) (time.Time, string, error)
	CreateTaskWithOptions(description, goal string, opts TaskCreateOptions) (*Task, error)
	SetParentRef(id int64, parentRef string) error
	ListTasks() ([]*Task, error)
	UpdateTask(id int64, patch TaskPatch) (*Task, error)
	GetTask(id int64) (*Task, error)
	SetPaused(id int64, paused bool) error
	Dequeue(id int64, clearMode bool) error
	SetStatus(id int64, status string) error
	SetTerminalStatusGuarded(id int64, status string) (won bool, err error)
	StampFirstRun(id int64, timeoutSeconds int) (*time.Time, error)
	DeleteTaskCascadePrepared(
		id int64,
		deleteAssets, deleteFindings, deleteLLMRecords bool,
		prepare func(TaskDeletePreparation) error,
	) (TaskDeleteResult, error)
	TaskLLMProfiles(taskID int64) ([]TaskLLMProfile, error)
	ReplaceTaskLLMProfiles(taskID int64, profileIDs []int64, activeProfileID int64) error
	MarkTaskLLMProfileQuotaExhaustedAtRevision(taskID, profileID, revision int64, reason string) (TaskLLMTransition, error)
	TaskListMetricsAll() (map[int64]TaskListMetrics, error)
}

// TaskListMetrics contains the aggregates rendered in task lists.
type TaskListMetrics struct {
	Tokens         TokenUsage
	LastActivity   int64
	Goals          GoalCounts
	RunningIntents int                   // kind='intent' 且 state='running' 的条数，即运行中 Worker 数
	Findings       FindingSeverityCounts // findings 表里该任务的漏洞数（按严重度分档）
}

type taskStoreImpl struct {
	db *DB
}

var _ TaskStore = (*taskStoreImpl)(nil)

// NewTaskStore borrows the initialized shared connection.
func NewTaskStore() TaskStore {
	return NewTaskStoreWithDB(GetDB())
}

// NewTaskStoreWithDB borrows an independently owned connection without opening
// another pool or initializing schema.
func NewTaskStoreWithDB(db *DB) TaskStore { return &taskStoreImpl{db: db} }

func (d *taskStoreImpl) core() (bun.IDB, error) {
	if d.db == nil || d.db.Core == nil {
		return nil, ErrDBUninitialized
	}
	return d.db.Core, nil
}

// TaskListMetricsAll returns list aggregates for every live task in one query.
// The lateral lookups use the per-exploration indexes instead of grouping the
// complete activity history on every poll.
func (d *taskStoreImpl) TaskListMetricsAll() (map[int64]TaskListMetrics, error) {
	if d.db == nil {
		return nil, ErrDBUninitialized
	}
	rows, err := d.db.Query(`
		SELECT task.exploration_id,
		       COALESCE(token_metrics.input_tokens,0),
		       COALESCE(token_metrics.output_tokens,0),
		       COALESCE(token_metrics.cache_read_tokens,0),
		       COALESCE(token_metrics.cache_write_tokens,0),
		       COALESCE(latest_activity.created_at,0),
		       COALESCE(goal_metrics.total,0),
		       COALESCE(goal_metrics.met,0),
		       COALESCE(intent_metrics.running,0),
		       COALESCE(finding_metrics.critical,0),
		       COALESCE(finding_metrics.high,0),
		       COALESCE(finding_metrics.medium,0),
		       COALESCE(finding_metrics.low,0)
		FROM tasks task
		LEFT JOIN LATERAL (
			SELECT SUM(input_tokens) AS input_tokens,
			       SUM(output_tokens) AS output_tokens,
			       SUM(cache_read_tokens) AS cache_read_tokens,
			       SUM(cache_write_tokens) AS cache_write_tokens
			FROM activity
			WHERE exploration_id=task.exploration_id AND kind='result'
		) token_metrics ON true
		LEFT JOIN LATERAL (
			SELECT EXTRACT(EPOCH FROM created_at)::bigint AS created_at
			FROM activity
			WHERE exploration_id=task.exploration_id
			ORDER BY created_at DESC
			LIMIT 1
		) latest_activity ON true
		LEFT JOIN LATERAL (
			SELECT COUNT(*) AS total,
			       COUNT(*) FILTER (WHERE state='met') AS met
			FROM exploration_nodes
			WHERE exploration_id=task.exploration_id AND kind='goal'
		) goal_metrics ON true
		LEFT JOIN LATERAL (
			SELECT COUNT(*) AS running
			FROM exploration_nodes
			WHERE exploration_id=task.exploration_id AND kind='intent' AND state='running'
		) intent_metrics ON true
		LEFT JOIN LATERAL (
			SELECT COUNT(*) FILTER (WHERE severity='critical') AS critical,
			       COUNT(*) FILTER (WHERE severity='high')     AS high,
			       COUNT(*) FILTER (WHERE severity='medium')   AS medium,
			       COUNT(*) FILTER (WHERE severity='low')      AS low
			FROM findings
			WHERE task_id=task.id
		) finding_metrics ON true
		WHERE task.deleted_at IS NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]TaskListMetrics{}
	for rows.Next() {
		var explorationID int64
		var metrics TaskListMetrics
		if err := rows.Scan(
			&explorationID,
			&metrics.Tokens.InputTokens,
			&metrics.Tokens.OutputTokens,
			&metrics.Tokens.CacheReadTokens,
			&metrics.Tokens.CacheWriteTokens,
			&metrics.LastActivity,
			&metrics.Goals.Total,
			&metrics.Goals.Met,
			&metrics.RunningIntents,
			&metrics.Findings.Critical,
			&metrics.Findings.High,
			&metrics.Findings.Medium,
			&metrics.Findings.Low,
		); err != nil {
			return nil, err
		}
		out[explorationID] = metrics
	}
	return out, rows.Err()
}

// Task is a row in the task registry (1:1 with an exploration).
type Task struct {
	bun.BaseModel `bun:"table:tasks,alias:task"`

	ID            int64      `bun:",pk,autoincrement" json:"id"`
	Name          string     `json:"name"` // 可选任务名称;空=未命名
	CategoryID    *int64     `json:"category_id,omitempty"`
	CategoryName  string     `bun:",scanonly" json:"category_name,omitempty"`
	Pinned        bool       `bun:"-" json:"pinned"`
	PinnedAt      *time.Time `json:"pinned_at,omitempty"`
	Description   string     `json:"description"`
	Goal          string     `json:"goal"`
	ExplorationID int64      `json:"exploration_id"`
	Status        string     `json:"status"`
	Paused        bool       `json:"paused"`
	Queued        bool       `json:"queued"`
	QueuedAt      *time.Time `json:"queued_at,omitempty"`
	QueueMode     string     `json:"queue_mode,omitempty"`
	LLMProfileID  *int64     `json:"llm_profile_id,omitempty"`
	// Task-level ordered LLM chain. LLMProfileID remains the compatibility alias
	// for ActiveLLMProfileID while older API clients still send one profile id.
	LLMProfileIDs      []int64    `bun:"-" json:"llm_profile_ids,omitempty"`
	ActiveLLMProfileID *int64     `json:"active_llm_profile_id,omitempty"`
	LLMChainRevision   int64      `json:"-"`
	LLMFailoverState   string     `bun:"-" json:"llm_failover_state,omitempty"`
	LLMFailoverReason  string     `bun:"-" json:"llm_failover_reason,omitempty"`
	SourceTaskIDs      []int64    `bun:"-" json:"source_task_ids,omitempty"`
	CompanyIDs         []int64    `bun:"-" json:"company_ids,omitempty"`
	ParentRef          string     `json:"parent_ref,omitempty"` // 父任务 id(编排 spawn 记录;空=顶层)
	CreatedAt          time.Time  `json:"created_at"`
	CompletedAt        *time.Time `json:"completed_at,omitempty"` // 进入终态(done/failed/timeout)的时刻;非终态为 nil
	// 任务级超时(见 docs/任务级超时与收尾设计.md)。
	TimeoutSeconds int        `json:"timeout_seconds"`        // 0=不限时
	FirstRunAt     *time.Time `json:"first_run_at,omitempty"` // 首次真正开始运行的时刻(非 created_at);nil=尚未运行
	DeadlineAt     *time.Time `json:"deadline_at,omitempty"`  // = first_run_at + timeout_seconds;nil=不限或未运行
	// planner 心跳触发间隔(秒)：距上轮 plan 结束/任务开始满该值且期间无触发 → 触发一轮。
	// 下限=默认=300(5min)，低于一律抬到 300(在 CreateTaskWithOptions 归一)。见 docs/planner-trigger-impl-plan.md
	PlanHeartbeatSeconds int `json:"plan_heartbeat_seconds"`
	// CoverageEnabled 是「资产覆盖度功能」总开关(默认 true)。false 时：不计算/不展示测试
	// 覆盖度、不自动累积 task_scope(source=auto)、不给 agent 开放 add_task_scope/
	// list_untested_assets、态势里不注入 coverage 块(scope 字段仍保留)。company 关联
	// (task_scope kind=company)与此开关无关，永不受影响。见 db/task_scope.go。
	CoverageEnabled bool `json:"coverage_enabled"`
}

var _ bun.AfterScanRowHook = (*Task)(nil)

// AfterScanRow derives the API pin flag from its persisted timestamp.
func (t *Task) AfterScanRow(context.Context) error {
	t.Pinned = t.PinnedAt != nil
	return nil
}

// IsTerminal reports whether a task status is a terminal (finished) state.
func IsTerminal(status string) bool {
	return dto.IsTaskTerminal(status)
}

// MinPlanHeartbeatSeconds 是 planner 心跳间隔的下限 = 默认 = 10min。
// 低于它(含缺省 0 / 负值 / 误配的小值)一律抬到 10min，防止把 planner 打爆。
const MinPlanHeartbeatSeconds = 600

// MaxTaskSourceCount bounds the amount of live inherited context one task can
// pull into every planner/main-agent prompt. Inheritance is intentionally direct
// only; keeping the fan-in bounded also prevents a single create request from
// multiplying graph and asset-context queries without limit.
const MaxTaskSourceCount = 8

// MaxTaskCompanyCount bounds the number of company asset scopes attached to a
// task. Company scopes are prompt context, and their currently attributed
// assets are snapshotted into the task at creation time.
const MaxTaskCompanyCount = 32

const taskCompanyAssetSource = "company"

var (
	ErrTaskCompanyIDsInvalid = errors.New("invalid task company ids")
	ErrTaskCompanyNotFound   = errors.New("task company not found")
)

// NormalizeTaskCompanyIDs validates IDs and removes duplicates while retaining
// the user's first-seen order.
func NormalizeTaskCompanyIDs(ids []int64) ([]int64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	seen := make(map[int64]struct{}, min(len(ids), MaxTaskCompanyCount))
	normalized := make([]int64, 0, min(len(ids), MaxTaskCompanyCount))
	for _, id := range ids {
		if id <= 0 {
			return nil, fmt.Errorf("%w: company id must be positive", ErrTaskCompanyIDsInvalid)
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		normalized = append(normalized, id)
		if len(normalized) > MaxTaskCompanyCount {
			return nil, fmt.Errorf("%w: got more than %d unique companies", ErrTaskCompanyIDsInvalid, MaxTaskCompanyCount)
		}
	}
	return normalized, nil
}

func normalizeHeartbeat(sec int) int {
	if sec < MinPlanHeartbeatSeconds {
		return MinPlanHeartbeatSeconds
	}
	return sec
}

// TaskCreateOptions contains the task data that must be committed atomically
// with the task/exploration row.
type TaskCreateOptions struct {
	Name                 string // 可选任务名称;空=未命名
	CategoryID           *int64
	SourceTaskIDs        []int64
	CompanyIDs           []int64
	LLMProfileIDs        []int64
	TimeoutSeconds       int
	PlanHeartbeatSeconds int
	// CoverageEnabled 是「资产覆盖度功能」开关;nil=默认开(true)，让不关心该开关的创建
	// 路径(编排 spawn、老 API)沿用原行为。仅 web 创建任务时可显式传 false 关闭。
	CoverageEnabled *bool
	// InterceptRules 是任务级资产拦截规则,创建时随任务在同一事务内写入 task_intercept_rules。
	InterceptRules []TaskInterceptRuleInput
}

// CreateTaskWithOptions creates an exploration, task, direct source relations,
// and the ordered task LLM chain in one transaction. The timeout starts at the
// first real run, when StampFirstRun records the deadline, rather than at creation.
func (d *taskStoreImpl) CreateTaskWithOptions(description, goal string, opts TaskCreateOptions) (*Task, error) {
	if len(opts.SourceTaskIDs) > MaxTaskSourceCount {
		return nil, fmt.Errorf("too many source tasks: got %d, maximum is %d", len(opts.SourceTaskIDs), MaxTaskSourceCount)
	}
	companyIDs, err := NormalizeTaskCompanyIDs(opts.CompanyIDs)
	if err != nil {
		return nil, err
	}
	opts.CompanyIDs = companyIDs
	if _, err := d.core(); err != nil {
		return nil, err
	}
	var t *Task
	err = d.db.RunInTx(context.Background(), func(ctx context.Context, op Operator) error {
		var expID int64
		if err := op.Core.NewInsert().Model(&map[string]any{"description": description, "goal": goal}).
			Table("explorations").Returning("id").Scan(ctx, &expID); err != nil {
			return err
		}
		// origin fact: the exploration graph's root, a KindFact node (state='origin')
		// holding the original task description. Goals/intents/findings descend from
		// it, and the seeded target asset is anchored to it as lineage (the asset graph
		// is global and shared, not isolated per task). Being a fact (not a special 'begin' kind) lets every
		// intent uniformly connect to a fact node, including the first ones.
		originPayload, _ := json.Marshal(map[string]any{
			"summary":     "任务起点：" + description + "；目标：" + goal,
			"description": description,
			"goal":        goal,
		})
		if _, err := op.Core.NewInsert().Model(&map[string]any{
			"exploration_id": expID, "kind": "fact", "payload": string(originPayload),
			"priority": 0, "state": "origin", "origin": "system",
		}).Table("exploration_nodes").Exec(ctx); err != nil {
			return err
		}
		if opts.TimeoutSeconds < 0 {
			opts.TimeoutSeconds = 0
		}
		opts.PlanHeartbeatSeconds = normalizeHeartbeat(opts.PlanHeartbeatSeconds)
		coverageEnabled := opts.CoverageEnabled == nil || *opts.CoverageEnabled
		var categoryName string
		if opts.CategoryID != nil {
			if *opts.CategoryID <= 0 {
				return fmt.Errorf("%w: category id must be positive", ErrTaskCategoryInvalid)
			}
			if err := op.Core.NewSelect().Table("task_categories").Column("name").Where("id = ?", *opts.CategoryID).Scan(ctx, &categoryName); err != nil {
				if err == sql.ErrNoRows {
					return ErrTaskCategoryNotFound
				}
				return err
			}
		}
		var active *int64
		if len(opts.LLMProfileIDs) > 0 {
			id := opts.LLMProfileIDs[0]
			active = &id
		}
		t = &Task{
			Name: opts.Name, CategoryID: opts.CategoryID, CategoryName: categoryName,
			Description: description, Goal: goal, ExplorationID: expID,
			LLMProfileID: active, ActiveLLMProfileID: active,
			LLMProfileIDs:  append([]int64(nil), opts.LLMProfileIDs...),
			SourceTaskIDs:  append([]int64(nil), opts.SourceTaskIDs...),
			CompanyIDs:     append([]int64(nil), opts.CompanyIDs...),
			TimeoutSeconds: opts.TimeoutSeconds, PlanHeartbeatSeconds: opts.PlanHeartbeatSeconds,
			CoverageEnabled: coverageEnabled,
		}
		if err := op.Core.NewInsert().Model(t).
			Column("name", "category_id", "description", "goal", "exploration_id", "llm_profile_id",
				"active_llm_profile_id", "timeout_seconds", "plan_heartbeat_seconds", "coverage_enabled").
			Returning("id, status, paused, created_at").Scan(ctx); err != nil {
			return err
		}
		if err := insertTaskRelations(ctx, op.Core, t.ID, opts.SourceTaskIDs); err != nil {
			return err
		}
		if err := insertTaskCompanies(ctx, op.Core, t.ID, opts.CompanyIDs); err != nil {
			return err
		}
		if err := insertTaskLLMProfiles(ctx, op.Core, t.ID, opts.LLMProfileIDs); err != nil {
			return err
		}
		if err := insertTaskInterceptRules(ctx, op.Core, t.ID, opts.InterceptRules); err != nil {
			return err
		}
		if len(opts.LLMProfileIDs) == 0 {
			t.LLMFailoverState = "default"
		} else {
			t.LLMFailoverState = "ready"
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return t, nil
}

// insertTaskRelations validates and inserts sources in the caller's task creation
// transaction so any invalid source rolls back all earlier inserts.
func insertTaskRelations(ctx context.Context, tx bun.IDB, taskID int64, sourceIDs []int64) error {
	seen := map[int64]bool{}
	for _, sourceID := range sourceIDs {
		if sourceID <= 0 || sourceID == taskID || seen[sourceID] {
			return fmt.Errorf("invalid or duplicate source task id %d", sourceID)
		}
		seen[sourceID] = true
		source := tx.NewSelect().
			Table("tasks").
			ColumnExpr("?::bigint AS task_id", taskID).
			ColumnExpr("id AS source_task_id").
			Where("id = ?", sourceID).
			Where("deleted_at IS NULL")
		res, err := tx.NewInsert().
			Table("task_relations").
			TableExpr("(?) AS source_task", source).
			Column("task_id", "source_task_id").
			Exec(ctx)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return fmt.Errorf("source task %d not found", sourceID)
		}
	}
	return nil
}

// insertTaskCompanies initializes company scope and asset provenance in the
// caller's task creation transaction. tx must be that transaction's executor.
func insertTaskCompanies(ctx context.Context, tx bun.IDB, taskID int64, companyIDs []int64) error {
	if len(companyIDs) == 0 {
		return nil
	}
	// Serialize the creation-time snapshot with company scope edits, which
	// rebuild assets.company_id. Hold this transaction lock through scope
	// insertion and asset provenance updates.
	if err := lockCompanyScopeMutation(ctx, tx); err != nil {
		return err
	}
	scopes := &taskScopeStoreImpl{core: tx}
	if err := scopes.insertCompanies(ctx, taskID, companyIDs); err != nil {
		return err
	}

	// Updating task_ids fires sync_task_asset_links, which first creates generic
	// source rows. The provenance upsert must therefore run afterwards so the
	// company name and creation-time reason remain visible to operators.
	if _, err := tx.NewUpdate().
		Table("assets").
		Set("task_ids = CASE WHEN ?0 = ANY(task_ids) THEN task_ids ELSE array_append(task_ids, ?0) END", taskID).
		Where("company_id = ANY(?::bigint[])", pgdialect.Array(companyIDs)).
		Exec(ctx); err != nil {
		return err
	}
	companyAssets := tx.NewSelect().
		TableExpr("assets AS asset").
		ColumnExpr("?::bigint AS task_id", taskID).
		ColumnExpr("asset.id AS asset_id").
		ColumnExpr("?::text AS source", taskCompanyAssetSource).
		ColumnExpr("'任务创建时关联企业：' || company.name AS source_summary").
		Join("JOIN companies AS company ON company.id = asset.company_id").
		Where("asset.company_id = ANY(?::bigint[])", pgdialect.Array(companyIDs)).
		Where("? = ANY(asset.task_ids)", taskID)
	if _, err := tx.NewInsert().
		Table("task_asset_links").
		TableExpr("(?) AS company_assets", companyAssets).
		Column("task_id", "asset_id", "source", "source_summary").
		On("CONFLICT (task_id, asset_id) DO UPDATE").
		Set("source = EXCLUDED.source").
		Set("source_summary = EXCLUDED.source_summary").
		Set("source_node_id = NULL").
		Exec(ctx); err != nil {
		return err
	}
	return nil
}

func insertTaskLLMProfiles(ctx context.Context, tx bun.IDB, taskID int64, profileIDs []int64) error {
	seen := map[int64]bool{}
	for position, profileID := range profileIDs {
		if profileID <= 0 || seen[profileID] {
			return fmt.Errorf("invalid or duplicate LLM profile id %d", profileID)
		}
		seen[profileID] = true
		if _, err := tx.NewInsert().Model(&map[string]any{"task_id": taskID, "profile_id": profileID, "position": position}).
			Table("task_llm_profiles").Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

// insertTaskInterceptRules inserts task-level rules within the task-creation
// transaction (mirrors insertTaskCompanies).
func insertTaskInterceptRules(ctx context.Context, tx bun.IDB, taskID int64, rules []TaskInterceptRuleInput) error {
	for _, r := range rules {
		if _, err := tx.NewInsert().Model(&map[string]any{
			"task_id": taskID, "enabled": r.Enabled, "action": normalizeRuleAction(r.Action),
			"kind": r.Kind, "pattern": r.Pattern, "note": r.Note,
		}).Table("task_intercept_rules").Exec(ctx); err != nil {
			return fmt.Errorf("insert task intercept rule %q: %w", r.Pattern, err)
		}
	}
	return nil
}

func selectTasks(core bun.IDB, model any) *bun.SelectQuery {
	return core.NewSelect().Model(model).
		ExcludeColumn("plan_heartbeat_seconds", "coverage_enabled").
		ColumnExpr("COALESCE(task.plan_heartbeat_seconds, 300) AS plan_heartbeat_seconds").
		ColumnExpr("COALESCE(task.coverage_enabled, true) AS coverage_enabled").
		ColumnExpr("COALESCE((SELECT category.name FROM task_categories AS category WHERE category.id = task.category_id), '') AS category_name").
		Where("task.deleted_at IS NULL")
}

// SetParentRef records a task's parent task id (编排 agent spawn_task 关联).
func (d *taskStoreImpl) SetParentRef(id int64, parentRef string) error {
	core, err := d.core()
	if err != nil {
		return err
	}
	ctx := context.Background()
	_, err = core.NewUpdate().Table("tasks").Set("parent_ref = NULLIF(?, '')", parentRef).Where("id = ?", id).Exec(ctx)
	return err
}

// ListTasks returns alive tasks with pinned tasks first, then newest ids.
func (d *taskStoreImpl) ListTasks() ([]*Task, error) {
	core, err := d.core()
	if err != nil {
		return nil, err
	}
	var out []*Task
	// id 是 BIGSERIAL，同一时刻创建的任务也有稳定且唯一的顺序。
	err = selectTasks(core, &out).
		OrderExpr("(pinned_at IS NOT NULL) DESC, pinned_at DESC NULLS LAST, id DESC").
		Scan(context.Background())
	if err != nil {
		return nil, err
	}
	if err := d.hydrateTasksContext(out); err != nil {
		return nil, err
	}
	return out, nil
}

// TaskPatch updates task list metadata without changing execution state.
type TaskPatch struct {
	Name   *string
	Pinned *bool
}

// UpdateTask applies a partial task name/pin mutation and returns the updated row.
// Re-pinning an already pinned task preserves its original position.
func (d *taskStoreImpl) UpdateTask(id int64, patch TaskPatch) (*Task, error) {
	core, err := d.core()
	if err != nil {
		return nil, err
	}
	task := &Task{ID: id}
	update := core.NewUpdate().Model(task).
		Set("name = CASE WHEN ?::boolean THEN ? ELSE name END", patch.Name != nil, patch.Name).
		Set(`pinned_at = CASE
			WHEN ?::boolean IS NULL THEN pinned_at
			WHEN ?::boolean THEN COALESCE(pinned_at, now())
			ELSE NULL END`, patch.Pinned, patch.Pinned).
		WherePK().Where("deleted_at IS NULL").Returning("*")
	// Select the returned row in the same statement so computed fields and NULL
	// defaults use the same model mapping without a second, racing read.
	err = selectTasks(core, task).With("updated", update).
		ModelTableExpr("updated AS task").Scan(context.Background())
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return task, nil
}

// GetTask returns one alive task (nil if not found/deleted).
func (d *taskStoreImpl) GetTask(id int64) (*Task, error) {
	core, err := d.core()
	if err != nil {
		return nil, err
	}
	t := new(Task)
	err = selectTasks(core, t).Where("task.id = ?", id).Scan(context.Background())
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	if err := d.hydrateTaskContext(t); err != nil {
		return nil, err
	}
	return t, nil
}

// SetPaused persists a task's paused flag.
func (d *taskStoreImpl) SetPaused(id int64, paused bool) error {
	core, err := d.core()
	if err != nil {
		return err
	}
	ctx := context.Background()
	_, err = core.NewUpdate().Table("tasks").Set("paused = ?", paused).Where("id = ?", id).Exec(ctx)
	return err
}

// Dequeue removes the concurrency hold. clearMode is false when a user pauses a
// queued task, preserving whether its next admission must bootstrap or resume.
func (d *taskStoreImpl) Dequeue(id int64, clearMode bool) error {
	core, err := d.core()
	if err != nil {
		return err
	}
	ctx := context.Background()
	_, err = core.NewUpdate().Table("tasks").Set("queued = false").Set("queued_at = NULL").
		Set("queue_mode = CASE WHEN ? THEN '' ELSE queue_mode END", clearMode).
		Where("id = ?", id).Exec(ctx)
	return err
}

// SetStatus updates a task's lifecycle status. Entering a terminal state
// (done/failed/timeout) stamps completed_at once (COALESCE keeps the first stamp
// stable); moving back to a non-terminal state clears it, so a re-run has no stale
// finish time.
func (d *taskStoreImpl) SetStatus(id int64, status string) error {
	core, err := d.core()
	if err != nil {
		return err
	}
	ctx := context.Background()
	_, err = core.NewUpdate().Table("tasks").Set("status = ?", status).
		Set("completed_at = CASE WHEN ? IN ('done','failed','timeout') THEN COALESCE(completed_at, now()) ELSE NULL END", status).
		Where("id = ?", id).Exec(ctx)
	return err
}

// SetTerminalStatusGuarded sets a terminal status only when the task is NOT already
// terminal, so a completed↔timeout race resolves to the first writer (won=true).
// Returns won=false (no error) when another terminal status already stuck — the
// caller then leaves it alone. Non-terminal transitions / re-run still use SetStatus.
func (d *taskStoreImpl) SetTerminalStatusGuarded(id int64, status string) (won bool, err error) {
	core, err := d.core()
	if err != nil {
		return false, err
	}
	ctx := context.Background()
	res, err := core.NewUpdate().Table("tasks").Set("status = ?", status).
		Set("completed_at = COALESCE(completed_at, now())").
		Where("id = ?", id).Where("status NOT IN ('done','failed','timeout')").Exec(ctx)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// StampFirstRun records a task's first-real-run moment and computes its absolute
// deadline (= now + timeoutSeconds). Idempotent: only stamps when first_run_at is
// still NULL, so restarts / re-entries keep the original clock. timeoutSeconds<=0
// leaves deadline_at NULL (不限时). Returns the resulting deadline (nil = 不限/未变).
func (d *taskStoreImpl) StampFirstRun(id int64, timeoutSeconds int) (*time.Time, error) {
	core, err := d.core()
	if err != nil {
		return nil, err
	}
	ctx := context.Background()
	var deadline *time.Time
	err = core.NewUpdate().Table("tasks").Set("first_run_at = COALESCE(first_run_at, now())").
		Set(`deadline_at = CASE
			WHEN first_run_at IS NOT NULL THEN deadline_at
			WHEN ? > 0 THEN now() + make_interval(secs => ?)
			ELSE NULL END`, timeoutSeconds, timeoutSeconds).
		Where("id = ?", id).Returning("deadline_at").Scan(ctx, &deadline)
	return deadline, err
}

// TaskAdmissionState contains the values committed by an admission transition.
// The caller publishes these to its in-memory task only after the write succeeds.
type TaskAdmissionState struct {
	QueuedAt    *time.Time
	QueueMode   string
	CompletedAt *time.Time
	FirstRunAt  *time.Time
	DeadlineAt  *time.Time
}

// ApplyTaskAdmission conditionally commits a transition from expectedStatus.
// sql.ErrNoRows means the task was deleted or its status changed concurrently.
func (d *taskStoreImpl) ApplyTaskAdmission(id int64, status string, queued bool, mode string, preservePosition bool, expectedStatus string) (TaskAdmissionState, error) {
	var state TaskAdmissionState
	core, err := d.core()
	if err != nil {
		return state, err
	}
	ctx := context.Background()
	err = core.NewUpdate().Table("tasks").
		Set("status = ?", status).
		Set("completed_at = CASE WHEN ? IN ('done','failed','timeout') THEN COALESCE(completed_at, now()) ELSE NULL END", status).
		Set("paused = false").Set("queued = ?", queued).
		Set(`queued_at = CASE WHEN NOT ? THEN NULL
			WHEN ? AND queued THEN COALESCE(queued_at, now()) ELSE now() END`, queued, preservePosition).
		Set(`queue_mode = CASE WHEN NOT ? THEN ''
			WHEN (? AND queued AND queue_mode = 'bootstrap') OR ? = 'bootstrap' THEN 'bootstrap'
			ELSE 'resume' END`, queued, preservePosition, mode).
		Set("first_run_at = CASE WHEN ? = 'timeout' AND ? NOT IN ('done','failed','timeout') THEN NULL ELSE first_run_at END", expectedStatus, status).
		Set("deadline_at = CASE WHEN ? = 'timeout' AND ? NOT IN ('done','failed','timeout') THEN NULL ELSE deadline_at END", expectedStatus, status).
		Where("id = ?", id).Where("deleted_at IS NULL").Where("status = ?", expectedStatus).
		Returning("queued_at, queue_mode, completed_at, first_run_at, deadline_at").Scan(ctx, &state)
	return state, err
}

// ApplyTaskPause removes a live task from the queue while retaining its mode.
func (d *taskStoreImpl) ApplyTaskPause(id int64) (string, error) {
	core, err := d.core()
	if err != nil {
		return "", err
	}
	ctx := context.Background()
	var mode string
	err = core.NewUpdate().Table("tasks").Set("paused = true").Set("queued = false").Set("queued_at = NULL").
		Where("id = ?", id).Where("deleted_at IS NULL").Where("paused = false").
		Where("status NOT IN ('done','failed','timeout')").
		Returning("COALESCE(queue_mode, '')").Scan(ctx, &mode)
	return mode, err
}

// EnqueueTask returns the committed FIFO position and queue mode.
func (d *taskStoreImpl) EnqueueTask(id int64, mode string) (time.Time, string, error) {
	core, err := d.core()
	if err != nil {
		return time.Time{}, "", err
	}
	ctx := context.Background()
	var queuedAt time.Time
	var committedMode string
	err = core.NewUpdate().Table("tasks").Set("queued = true").
		Set("queued_at = CASE WHEN queued THEN COALESCE(queued_at, now()) ELSE now() END").
		Set("queue_mode = CASE WHEN queue_mode = 'bootstrap' OR ? = 'bootstrap' THEN 'bootstrap' ELSE 'resume' END", mode).
		Where("id = ?", id).Where("deleted_at IS NULL").
		Returning("queued_at, queue_mode").Scan(ctx, &queuedAt, &committedMode)
	return queuedAt, committedMode, err
}

// TaskDeleteResult reports optional related-data cleanup performed in the same
// transaction as the task/exploration delete.
type TaskDeleteResult struct {
	AssetsDeleted     int64
	AssetsDetached    int64
	FindingsDeleted   int64
	LLMRecordsDeleted int64
}

// TaskDeletePreparation is produced inside the PostgreSQL deletion transaction
// after asset and anchor writers have been excluded. Prepare callbacks may use
// TrafficHosts to stage an external traffic deletion before PostgreSQL commits.
type TaskDeletePreparation struct {
	ExplorationID int64
	TrafficHosts  []string
}

// DeleteTaskCascadePrepared hard-deletes the task and its exploration subgraph.
// Optional cleanup removes standalone findings, LLM records, and exclusively
// owned assets; shared assets retain their other owners. It coordinates reversible
// external deletion with the PostgreSQL cascade. When prepare is non-nil,
// host ownership is resolved and
// prepare is invoked inside this transaction while asset and anchor writers are
// excluded. The locks remain held through commit, closing the window where a
// host could become shared after its traffic had already been staged.
//
// prepare must only stage reversible work. Any returned error or later database
// error rolls PostgreSQL back; the caller remains responsible for rolling back
// external work that its callback staged successfully.
func (d *taskStoreImpl) DeleteTaskCascadePrepared(
	id int64,
	deleteAssets, deleteFindings, deleteLLMRecords bool,
	prepare func(TaskDeletePreparation) error,
) (TaskDeleteResult, error) {
	if _, err := d.core(); err != nil {
		return TaskDeleteResult{}, err
	}
	var result TaskDeleteResult
	err := d.db.RunInTx(context.Background(), func(ctx context.Context, op Operator) error {
		var expID int64
		if err := op.Core.NewSelect().Table("tasks").Column("exploration_id").Where("id = ?", id).For("UPDATE").Scan(ctx, &expID); err != nil {
			if err == sql.ErrNoRows {
				return nil // already gone
			}
			return err
		}

		if deleteAssets || prepare != nil {
			if err := lockTaskDeletionAssets(ctx, op.Core); err != nil {
				return err
			}
		}
		if prepare != nil {
			assets := &assetStoreImpl{core: op.Core}
			hosts, err := assets.HostsForTaskDeletion(id, expID)
			if err != nil {
				return err
			}
			if err := prepare(TaskDeletePreparation{
				ExplorationID: expID,
				TrafficHosts:  hosts,
			}); err != nil {
				return err
			}
		}
		if deleteAssets {
			var err error
			result.AssetsDeleted, result.AssetsDetached, err = deleteTaskAssets(ctx, op.Core, id, expID)
			if err != nil {
				return err
			}
		}
		if deleteFindings {
			res, err := op.Core.NewDelete().Table("findings").Where("task_id = ?", id).Exec(ctx)
			if err != nil {
				return err
			}
			result.FindingsDeleted, _ = res.RowsAffected()
		}
		if deleteLLMRecords {
			res, err := op.Core.NewDelete().Table("llm_records").Where("COALESCE(task_id, '') = ?", strconv.FormatInt(id, 10)).Exec(ctx)
			if err != nil {
				return err
			}
			result.LLMRecordsDeleted, _ = res.RowsAffected()
		}
		// llm_usage (the token metering ledger) is intentionally NOT deleted with the
		// task — it is kept as historical accounting even after the task is gone.
		if _, err := op.Core.NewDelete().Table("tasks").Where("id = ?", id).Exec(ctx); err != nil {
			return err
		}
		if _, err := op.Core.NewDelete().Table("explorations").Where("id = ?", expID).Exec(ctx); err != nil {
			return err
		}
		return nil
	})
	return result, err
}

// lockTaskDeletionAssets excludes asset and anchor writers until commit. Keep
// this fixed table order after the task row lock to prevent new ownership or
// anchor references, including distinct asset rows for an existing host.
func lockTaskDeletionAssets(ctx context.Context, tx bun.IDB) error {
	_, err := tx.NewRaw(`LOCK TABLE assets, exploration_anchors IN SHARE ROW EXCLUSIVE MODE`).Exec(ctx)
	return err
}

// deleteTaskAssets runs after lockTaskDeletionAssets in the same transaction.
// Ownership is the union of explicit task_ids and this exploration's anchors.
// An asset is deletable only when no other live task references it through
// either mechanism. Shared assets retain their other owners.
func deleteTaskAssets(ctx context.Context, tx bun.IDB, id, expID int64) (deleted, detached int64, err error) {
	anchoredAssets := tx.NewSelect().
		TableExpr("exploration_anchors AS ea").
		Column("ea.asset_id").
		Join("JOIN exploration_nodes AS n ON n.id = ea.node_id").
		Where("n.exploration_id = ?", expID)
	candidateAssets := tx.NewSelect().
		Table("assets").
		Column("id").
		Where("? = ANY(task_ids)", id).
		Union(anchoredAssets)

	otherTaskOwners := tx.NewSelect().
		TableExpr("tasks AS t").
		ColumnExpr("1").
		Where("t.id <> ?", id).
		Where("t.deleted_at IS NULL").
		Where("t.id = ANY(a.task_ids)")
	otherAnchorOwners := tx.NewSelect().
		TableExpr("exploration_anchors AS ea").
		ColumnExpr("1").
		Join("JOIN exploration_nodes AS n ON n.id = ea.node_id").
		Join("JOIN tasks AS t ON t.exploration_id = n.exploration_id").
		Where("ea.asset_id = a.id").
		Where("t.id <> ?", id).
		Where("t.deleted_at IS NULL")
	deletable := tx.NewSelect().
		TableExpr("assets AS a").
		Column("a.id").
		Join("JOIN candidate_assets AS c ON c.id = a.id").
		Where("NOT EXISTS (?)", otherTaskOwners).
		Where("NOT EXISTS (?)", otherAnchorOwners)

	res, err := tx.NewDelete().
		With("candidate_assets", candidateAssets).
		With("deletable", deletable).
		TableExpr("assets AS a").
		TableExpr("deletable AS d").
		Where("a.id = d.id").
		Exec(ctx)
	if err != nil {
		return deleted, detached, err
	}
	deleted, _ = res.RowsAffected()

	res, err = tx.NewUpdate().Table("assets").Set("task_ids = array_remove(task_ids, ?)", id).Where("? = ANY(task_ids)", id).Exec(ctx)
	if err != nil {
		return deleted, detached, err
	}
	detached, _ = res.RowsAffected()
	return deleted, detached, nil
}
