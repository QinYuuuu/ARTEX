package db

import (
	"context"
	"database/sql"
	"strconv"

	"github.com/uptrace/bun"
)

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
			assets := &assetStoreImpl{db: d.db}
			hosts, err := assets.hostsForTaskDeletion(assets.taskDeletionHostsQuery(id, expID).Conn(op.Core))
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
