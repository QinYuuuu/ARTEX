package db

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/uptrace/bun"
)

const IntentBlockedLLMQuota = "llm_quota_exhausted"

// TaskLLMProfile is one ordered entry in a task's explicit failover chain.
type TaskLLMProfile struct {
	ProfileID   int64      `json:"profile_id"`
	Position    int        `json:"position"`
	Status      string     `json:"status"`
	LastError   string     `json:"last_error,omitempty"`
	ExhaustedAt *time.Time `json:"exhausted_at,omitempty"`
}

// TaskSource identifies one directly related task and its exploration.
type TaskSource struct {
	TaskID        int64
	ExplorationID int64
	Description   string
	Goal          string
	Status        string
}

// TaskLLMTransition reports the shared task-level result of marking one profile
// quota-exhausted. NextProfileID is nil when the explicit chain is exhausted.
type TaskLLMTransition struct {
	PreviousProfileID int64
	NextProfileID     *int64
	ChainExhausted    bool
	Advanced          bool
	// Stale means the chain was replaced after the failing call selected its
	// provider. The caller may retry a pre-stream request against the new chain,
	// but must not report or persist a transition for this result.
	Stale bool
}

func (d *taskStoreImpl) hydrateTaskContext(t *Task) error {
	if t == nil {
		return nil
	}
	// A nil cursor on a non-empty chain is a persisted end-of-chain marker. Do not
	// repair it from an earlier ready entry: the user may have manually selected a
	// profile in the middle and legitimately exhausted every candidate after it.
	legacyProfileID, activeProfileID, revision, chain, err := d.taskLLMContext(t.ID)
	if err != nil {
		return err
	}
	sources, err := d.taskSourceIDs(t.ID)
	if err != nil {
		return err
	}
	t.SourceTaskIDs = sources
	companies, err := d.taskCompanyIDs(t.ID)
	if err != nil {
		return err
	}
	t.CompanyIDs = companies
	applyTaskLLMContext(t, legacyProfileID, activeProfileID, revision, chain)
	return nil
}

func applyTaskLLMContext(
	t *Task,
	legacyProfileID, activeProfileID *int64,
	revision int64,
	chain []TaskLLMProfile,
) {
	t.LLMProfileID = legacyProfileID
	t.ActiveLLMProfileID = activeProfileID
	t.LLMChainRevision = revision
	t.LLMProfileIDs = make([]int64, 0, len(chain))
	t.LLMFailoverState = "default"
	t.LLMFailoverReason = ""
	var latest *TaskLLMProfile
	activeReady := false
	for i := range chain {
		entry := chain[i]
		t.LLMProfileIDs = append(t.LLMProfileIDs, entry.ProfileID)
		if t.ActiveLLMProfileID != nil && entry.ProfileID == *t.ActiveLLMProfileID && entry.Status == "ready" {
			activeReady = true
		}
		if entry.ExhaustedAt != nil && (latest == nil || entry.ExhaustedAt.After(*latest.ExhaustedAt)) {
			copy := entry
			latest = &copy
		}
	}
	if len(chain) > 0 {
		if activeReady {
			t.LLMFailoverState = "ready"
		} else {
			t.LLMFailoverState = "chain_exhausted"
		}
	}
	if latest != nil {
		t.LLMFailoverReason = latest.LastError
	}
}

type taskBatchContext struct {
	legacyProfileID *int64
	activeProfileID *int64
	revision        int64
	chain           []TaskLLMProfile
	sourceIDs       []int64
	companyIDs      []int64
}

// taskLLMContextRow keeps the nullable profile id from the LEFT JOIN distinct
// from an actual chain entry, so tasks using the default model have no chain.
type taskLLMContextRow struct {
	TaskID             int64
	LLMProfileID       *int64
	ActiveLLMProfileID *int64
	LLMChainRevision   int64
	ProfileID          *int64
	Position           int
	Status             string
	LastError          string
	ExhaustedAt        *time.Time
}

// taskLLMContexts reads each cursor and its ordered chain in one statement so
// concurrent chain edits cannot produce a mismatched cursor/chain snapshot.
func (d *taskStoreImpl) taskLLMContexts(ids []int64) (map[int64]*taskBatchContext, error) {
	core, err := d.core()
	if err != nil {
		return nil, err
	}
	var rows []taskLLMContextRow
	err = core.NewSelect().TableExpr("tasks AS t").
		ColumnExpr("t.id AS task_id").
		Column("t.llm_profile_id", "t.active_llm_profile_id", "t.llm_chain_revision").
		Column("p.profile_id", "p.position", "p.status", "p.exhausted_at").
		ColumnExpr("COALESCE(p.last_error, '') AS last_error").
		Join("LEFT JOIN task_llm_profiles AS p ON p.task_id = t.id").
		Where("t.id IN (?)", bun.In(ids)).
		OrderExpr("t.id, p.position NULLS LAST").
		Scan(context.Background(), &rows)
	if err != nil {
		return nil, err
	}
	contexts := make(map[int64]*taskBatchContext, len(ids))
	for _, row := range rows {
		state := contexts[row.TaskID]
		if state == nil {
			state = &taskBatchContext{
				legacyProfileID: row.LLMProfileID,
				activeProfileID: row.ActiveLLMProfileID,
				revision:        row.LLMChainRevision,
			}
			contexts[row.TaskID] = state
		}
		if row.ProfileID != nil {
			state.chain = append(state.chain, TaskLLMProfile{
				ProfileID: *row.ProfileID, Position: row.Position,
				Status: row.Status, LastError: row.LastError, ExhaustedAt: row.ExhaustedAt,
			})
		}
	}
	return contexts, nil
}

// hydrateTasksContext loads every task's LLM chain, source tasks, and company
// scopes with three bulk queries. ListTasks used to issue these queries once per
// task, making startup and task-list hydration grow as 3N+1 database round trips.
func (d *taskStoreImpl) hydrateTasksContext(tasks []*Task) error {
	ids := make([]int64, 0, len(tasks))
	for _, task := range tasks {
		if task != nil {
			ids = append(ids, task.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	core, err := d.core()
	if err != nil {
		return err
	}
	contexts, err := d.taskLLMContexts(ids)
	if err != nil {
		return err
	}
	// A task can disappear between the list and context queries. Preserve the
	// previous behavior by returning its already-read row with empty context.
	for _, id := range ids {
		if contexts[id] == nil {
			contexts[id] = &taskBatchContext{}
		}
	}
	var sources []struct {
		TaskID       int64
		SourceTaskID int64
	}
	err = core.NewSelect().Table("task_relations").
		Column("task_id", "source_task_id").
		Where("task_id IN (?)", bun.In(ids)).
		Order("task_id", "created_at", "source_task_id").
		Scan(context.Background(), &sources)
	if err != nil {
		return err
	}
	for _, source := range sources {
		state := contexts[source.TaskID]
		state.sourceIDs = append(state.sourceIDs, source.SourceTaskID)
	}
	var companies []struct {
		TaskID    int64
		CompanyID int64
	}
	err = core.NewSelect().Table("task_scope").
		Column("task_id", "company_id").
		Where("task_id IN (?)", bun.In(ids)).
		Where("kind = ?", "company").Where("company_id IS NOT NULL").
		Order("task_id", "id").Scan(context.Background(), &companies)
	if err != nil {
		return err
	}
	for _, company := range companies {
		state := contexts[company.TaskID]
		state.companyIDs = append(state.companyIDs, company.CompanyID)
	}
	for _, task := range tasks {
		if task == nil {
			continue
		}
		state := contexts[task.ID]
		task.SourceTaskIDs = state.sourceIDs
		task.CompanyIDs = state.companyIDs
		applyTaskLLMContext(task, state.legacyProfileID, state.activeProfileID, state.revision, state.chain)
	}
	return nil
}

func (d *taskStoreImpl) taskLLMContext(taskID int64) (*int64, *int64, int64, []TaskLLMProfile, error) {
	contexts, err := d.taskLLMContexts([]int64{taskID})
	if err != nil {
		return nil, nil, 0, nil, err
	}
	state := contexts[taskID]
	if state == nil {
		return nil, nil, 0, nil, sql.ErrNoRows
	}
	return state.legacyProfileID, state.activeProfileID, state.revision, state.chain, nil
}

func (d *taskStoreImpl) taskSourceIDs(taskID int64) ([]int64, error) {
	core, err := d.core()
	if err != nil {
		return nil, err
	}
	var out []int64
	err = core.NewSelect().Table("task_relations").Column("source_task_id").
		Where("task_id = ?", taskID).Order("created_at", "source_task_id").
		Scan(context.Background(), &out)
	return out, err
}

// taskCompanyIDs returns the companies whose asset scopes are available to the
// task. The task_scope rows remain the single source of truth.
func (d *taskStoreImpl) taskCompanyIDs(taskID int64) ([]int64, error) {
	core, err := d.core()
	if err != nil {
		return nil, err
	}
	var out []int64
	err = core.NewSelect().Table("task_scope").Column("company_id").
		Where("task_id = ?", taskID).
		Where("kind = ?", "company").Where("company_id IS NOT NULL").
		Order("id").Scan(context.Background(), &out)
	return out, err
}

func (d *taskStoreImpl) TaskLLMProfiles(taskID int64) ([]TaskLLMProfile, error) {
	core, err := d.core()
	if err != nil {
		return nil, err
	}
	var out []TaskLLMProfile
	err = core.NewSelect().Table("task_llm_profiles").
		Column("profile_id", "position", "status", "exhausted_at").
		ColumnExpr("COALESCE(last_error, '') AS last_error").
		Where("task_id = ?", taskID).Order("position").
		Scan(context.Background(), &out)
	return out, err
}

// ReplaceTaskLLMProfiles atomically replaces and resets the explicit task chain.
// activeProfileID=0 selects the first entry. An empty list restores the existing
// agent-binding/global fallback behavior.
// 终态(done/failed/timeout)任务同样允许改链:任务结束后主 Agent 对话仍会走这条链,
// 链上模型不可用时必须能换,否则已完成任务就再也没法交互了。
func (d *taskStoreImpl) ReplaceTaskLLMProfiles(taskID int64, profileIDs []int64, activeProfileID int64) error {
	if _, err := d.core(); err != nil {
		return err
	}
	return d.db.RunInTx(context.Background(), func(ctx context.Context, op Operator) error {
		// Keep the task -> profile lock order shared by all task LLM mutations and
		// DeleteProfile. Inserts below may take KEY SHARE locks on llm_profiles for
		// their foreign keys, so the task row must be locked before any of them.
		var lockedID int64
		if err := op.Core.NewSelect().Table("tasks").Column("id").Where("id = ?", taskID).
			Where("deleted_at IS NULL").For("UPDATE").Scan(ctx, &lockedID); err != nil {
			if err == sql.ErrNoRows {
				return fmt.Errorf("task %d not found", taskID)
			}
			return err
		}
		if _, err := op.Core.NewDelete().Table("task_llm_profiles").Where("task_id = ?", taskID).Exec(ctx); err != nil {
			return err
		}
		if err := insertTaskLLMProfiles(ctx, op.Core, taskID, profileIDs); err != nil {
			return err
		}
		if len(profileIDs) == 0 {
			activeProfileID = 0
		} else if activeProfileID == 0 {
			activeProfileID = profileIDs[0]
		}
		if activeProfileID > 0 {
			found := false
			for _, id := range profileIDs {
				found = found || id == activeProfileID
			}
			if !found {
				return fmt.Errorf("active LLM profile %d is not in the task chain", activeProfileID)
			}
		}
		var active any
		if activeProfileID > 0 {
			active = activeProfileID
		}
		if _, err := op.Core.NewUpdate().Table("tasks").Set("active_llm_profile_id = ?", active).
			Set("llm_profile_id = ?", active).Set("llm_chain_revision = llm_chain_revision + 1").
			Where("id = ?", taskID).Exec(ctx); err != nil {
			return err
		}
		return nil
	})
}

// MarkTaskLLMProfileQuotaExhaustedAtRevision applies a provider failure only
// when it belongs to the chain snapshot used to start that call.
func (d *taskStoreImpl) MarkTaskLLMProfileQuotaExhaustedAtRevision(taskID, profileID, revision int64, reason string) (TaskLLMTransition, error) {
	if _, err := d.core(); err != nil {
		return TaskLLMTransition{}, err
	}
	var out TaskLLMTransition
	err := d.db.RunInTx(context.Background(), func(ctx context.Context, op Operator) error {
		var (
			active          sql.NullInt64
			currentRevision int64
		)
		if err := op.Core.NewSelect().Table("tasks").Column("active_llm_profile_id", "llm_chain_revision").
			Where("id = ?", taskID).For("UPDATE").Scan(ctx, &active, &currentRevision); err != nil {
			return err
		}
		out.PreviousProfileID = profileID
		if revision != currentRevision {
			out.Stale = true
			return nil
		}
		var (
			position    int
			entryStatus string
		)
		if err := op.Core.NewSelect().Table("task_llm_profiles").Column("position", "status").
			Where("task_id = ?", taskID).Where("profile_id = ?", profileID).Scan(ctx, &position, &entryStatus); err != nil {
			if err == sql.ErrNoRows {
				// The chain was edited while this request was in flight. Its provider
				// error remains valid for the caller, but it must not mutate the new chain.
				return nil
			}
			return err
		}
		// Once the cursor reached the end, late failures must be idempotent. This also
		// prevents an older in-flight request from reviving a ready entry before a
		// manually selected starting position.
		if !active.Valid {
			out.ChainExhausted = true
			return nil
		}
		reason = truncateUTF8(strings.TrimSpace(reason), 1000)
		if entryStatus != "quota_exhausted" {
			if _, err := op.Core.NewUpdate().Table("task_llm_profiles").Set("status = ?", "quota_exhausted").
				Set("last_error = ?", reason).Set("exhausted_at = now()").
				Where("task_id = ?", taskID).Where("profile_id = ?", profileID).Exec(ctx); err != nil {
				return err
			}
		}
		if active.Valid && active.Int64 != profileID {
			next := active.Int64
			out.NextProfileID = &next
			return nil
		}
		var next int64
		err := op.Core.NewSelect().Table("task_llm_profiles").Column("profile_id").
			Where("task_id = ?", taskID).Where("position > ?", position).Where("status = ?", "ready").
			Order("position").Limit(1).Scan(ctx, &next)
		switch err {
		case nil:
			out.Advanced = true
			out.NextProfileID = &next
			if _, err := op.Core.NewUpdate().Table("tasks").Set("active_llm_profile_id = ?", next).
				Set("llm_profile_id = ?", next).Set("llm_chain_revision = llm_chain_revision + 1").
				Where("id = ?", taskID).Exec(ctx); err != nil {
				return err
			}
		case sql.ErrNoRows:
			out.Advanced = true
			out.ChainExhausted = true
			if _, err := op.Core.NewUpdate().Table("tasks").Set("active_llm_profile_id = NULL").
				Set("llm_profile_id = NULL").Set("llm_chain_revision = llm_chain_revision + 1").
				Where("id = ?", taskID).Exec(ctx); err != nil {
				return err
			}
		default:
			return err
		}
		return nil
	})
	return out, err
}

func truncateUTF8(value string, maxBytes int) string {
	value = strings.ToValidUTF8(value, "\uFFFD")
	if maxBytes <= 0 {
		return ""
	}
	if len(value) <= maxBytes {
		return value
	}
	end := maxBytes
	for end > 0 && !utf8.ValidString(value[:end]) {
		end--
	}
	return value[:end]
}

func (s *explorationStore) SetIntentBlockedReason(id int64, reason string) error {
	_, err := s.db.Exec(`UPDATE exploration_nodes
SET state='blocked', blocked_reason=NULLIF($1,''), completed_at=now()
WHERE id=$2 AND exploration_id=$3 AND kind='intent'`, reason, id, s.expID)
	return err
}

func (s *explorationStore) ReopenIntentsByBlockedReason(reason string) (int64, error) {
	res, err := s.db.Exec(`UPDATE exploration_nodes
SET state='open', blocked_reason=NULL, completed_at=NULL
WHERE exploration_id=$1 AND kind='intent' AND state='blocked' AND blocked_reason=$2`, s.expID, reason)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}
