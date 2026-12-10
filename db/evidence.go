package db

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/uptrace/bun"
)

// EvidenceStore owns the database side of evidence persistence. File callbacks
// run under the same advisory lock as metadata changes, exports and collection.
// Callbacks must not acquire another evidence lock.
type EvidenceStore interface {
	Record(context.Context, RecordFindingInput, func() ([]PreparedTrafficEvidence, error)) (*RecordedFinding, error)
	Bind(context.Context, int64, func() ([]PreparedTrafficEvidence, error)) (*FindingTraffic, error)
	WithBinding(context.Context, int64, int64, func(FindingTrafficBinding) error) error
	WithExport(context.Context, []int64, func([]FindingEvidenceExport) error) error
	WithLock(context.Context, func() error) error
	Collect(context.Context, time.Time, func(map[string]bool) error) error
}

type evidenceStore struct {
	db *DB
}

var _ EvidenceStore = (*evidenceStore)(nil)

// NewEvidenceStore borrows the initialized shared connection.
func NewEvidenceStore() EvidenceStore { return NewEvidenceStoreWithDB(GetDB()) }

// NewEvidenceStoreWithDB borrows an independently owned connection.
func NewEvidenceStoreWithDB(db *DB) EvidenceStore { return &evidenceStore{db: db} }

func (s *evidenceStore) withTx(ctx context.Context, fn func(*sql.Tx) error) error {
	if s.db == nil || s.db.BunDB == nil {
		return errors.New("evidence database is not initialized")
	}
	return s.db.RunInTx(ctx, func(ctx context.Context, op Operator) error {
		tx := op.Core.(bun.Tx)
		if _, err := tx.Tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, FindingEvidenceLockKey); err != nil {
			return err
		}
		// Existing SQL uses PostgreSQL positional placeholders. All helpers receive
		// the same underlying transaction owned by RunInTx.
		return fn(tx.Tx)
	})
}

func (s *evidenceStore) WithLock(ctx context.Context, fn func() error) error {
	return s.withTx(ctx, func(*sql.Tx) error { return fn() })
}

func (s *evidenceStore) Record(ctx context.Context, in RecordFindingInput, prepare func() ([]PreparedTrafficEvidence, error)) (out *RecordedFinding, err error) {
	err = s.withTx(ctx, func(tx *sql.Tx) error {
		if err := LockTaskEvidenceTx(tx, in.TaskID); err != nil {
			return err
		}
		prepared, err := prepare()
		if err != nil {
			return err
		}
		out, err = RecordFindingTx(ctx, tx, in, prepared)
		return err
	})
	return
}

func (s *evidenceStore) Bind(ctx context.Context, findingID int64, prepare func() ([]PreparedTrafficEvidence, error)) (out *FindingTraffic, err error) {
	err = s.withTx(ctx, func(tx *sql.Tx) error {
		if err := LockFindingEvidenceTx(tx, findingID, nil); err != nil {
			return err
		}
		prepared, err := prepare()
		if err != nil {
			return err
		}
		if err := AddFindingTrafficTx(tx, findingID, prepared); err != nil {
			return err
		}
		out, err = FindingTrafficTx(tx, findingID)
		return err
	})
	return
}

func (s *evidenceStore) WithBinding(ctx context.Context, findingID, bindingID int64, fn func(FindingTrafficBinding) error) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		list, err := FindingTrafficTx(tx, findingID)
		if err != nil {
			return err
		}
		for _, binding := range list.Bindings {
			if binding.ID == bindingID {
				return fn(binding)
			}
		}
		return ErrEvidenceNotFound
	})
}

// WithExport freezes report text and evidence versions until body copying ends.
func (s *evidenceStore) WithExport(ctx context.Context, findingIDs []int64, copyBodies func([]FindingEvidenceExport) error) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		out := make([]FindingEvidenceExport, 0, len(findingIDs))
		for _, id := range findingIDs {
			list, err := FindingTrafficTx(tx, id)
			if err != nil {
				return err
			}
			item := FindingEvidenceExport{FindingID: id, Traffic: list}
			if err := tx.QueryRowContext(ctx, `SELECT report FROM findings WHERE id=$1`, id).Scan(&item.Report); err != nil {
				return err
			}
			out = append(out, item)
		}
		return copyBodies(out)
	})
}

// Collect expires unreferenced metadata, then supplies all live body hashes to
// filesystem collection. Its callback runs before commit and under the lock.
func (s *evidenceStore) Collect(ctx context.Context, now time.Time, collectBodies func(map[string]bool) error) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE traffic_evidence_snapshots s SET unreferenced_at=$1
WHERE unreferenced_at IS NULL AND NOT EXISTS(SELECT 1 FROM finding_traffic_bindings b WHERE b.snapshot_id=s.id)`, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM traffic_evidence_snapshots s WHERE unreferenced_at<$1
AND NOT EXISTS(SELECT 1 FROM finding_traffic_bindings b WHERE b.snapshot_id=s.id)`, now.Add(-24*time.Hour)); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT req_hash FROM traffic_evidence_snapshots UNION SELECT resp_hash FROM traffic_evidence_snapshots`)
		if err != nil {
			return err
		}
		defer rows.Close()
		refs := map[string]bool{}
		for rows.Next() {
			var hash string
			if err := rows.Scan(&hash); err != nil {
				return err
			}
			refs[hash] = true
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		return collectBodies(refs)
	})
}
