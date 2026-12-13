package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Autumn-27/artex/common/dto"
)

type FindingTrafficBinding struct {
	ID         int64                   `json:"id,string"`
	FindingID  int64                   `json:"finding_id,string"`
	SnapshotID string                  `json:"snapshot_id"`
	Role       string                  `json:"role"`
	Note       string                  `json:"note"`
	Position   int                     `json:"position"`
	CreatedAt  time.Time               `json:"created_at"`
	Snapshot   TrafficEvidenceSnapshot `json:"snapshot"`
}

type FindingTraffic struct {
	FindingID     int64                   `json:"finding_id,string"`
	Version       int64                   `json:"version"`
	ReportVersion int64                   `json:"report_version"`
	Bindings      []FindingTrafficBinding `json:"bindings"`
}

// FindingTrafficBindingStore owns finding_traffic_bindings metadata. All reads
// and writes share the evidence lock used by file storage and archive restore.
type FindingTrafficBindingStore interface {
	GetFindingTraffic(context.Context, int64) (*FindingTraffic, error)
	EditFindingTraffic(context.Context, int64, int64, int64, *string, *string, bool, []int64) error
}

type findingTrafficBindingStore struct{ db *DB }

var _ FindingTrafficBindingStore = (*findingTrafficBindingStore)(nil)

func NewFindingTrafficBindingStore() FindingTrafficBindingStore {
	return NewFindingTrafficBindingStoreWithDB(GetDB())
}

func NewFindingTrafficBindingStoreWithDB(d *DB) FindingTrafficBindingStore {
	if d == nil {
		return nil
	}
	return &findingTrafficBindingStore{db: d}
}

const findingEvidenceLockKey = FindingEvidenceLockKey

func (d *DB) GetFindingTraffic(ctx context.Context, findingID int64) (*FindingTraffic, error) {
	return NewFindingTrafficBindingStoreWithDB(d).GetFindingTraffic(ctx, findingID)
}
func (d *DB) EditFindingTraffic(ctx context.Context, findingID, bindingID, version int64, role, note *string, remove bool, order []int64) error {
	return NewFindingTrafficBindingStoreWithDB(d).EditFindingTraffic(ctx, findingID, bindingID, version, role, note, remove, order)
}

func ArchiveEvidenceSnapshots(snapshot *dto.TaskArchiveSnapshot) ([]TrafficEvidenceSnapshot, error) {
	var out []TrafficEvidenceSnapshot
	if len(snapshot.Tables.TrafficEvidenceSnapshots) > 0 && snapshot.FormatVersion < 3 {
		return nil, ErrTaskArchiveFormatMismatch
	}
	for _, row := range snapshot.Tables.TrafficEvidenceSnapshots {
		out = append(out, TrafficEvidenceSnapshot{
			ID: row.ID, SourceTrafficID: row.SourceTrafficID, CapturedAt: row.CapturedAt, URL: row.URL, Method: row.Method,
			Status: row.Status, ContentType: row.ContentType, ReqHead: row.ReqHead, RespHead: row.RespHead,
			ReqHash: row.ReqHash, RespHash: row.RespHash, ReqLen: row.ReqLen, RespLen: row.RespLen, CreatedAt: row.CreatedAt,
		})
	}
	return out, nil
}

func (d *taskArchiveStoreImpl) restoreFindingTrafficTx(tx *sql.Tx, snapshot *dto.TaskArchiveSnapshot) error {
	snapshots, err := ArchiveEvidenceSnapshots(snapshot)
	if err != nil {
		return err
	}
	allowed := map[string]bool{}
	for _, v := range snapshots {
		if allowed[v.ID] {
			return errors.New("duplicate archived evidence snapshot")
		}
		allowed[v.ID] = true
		if err = InsertEvidenceSnapshotTx(tx, v); err != nil {
			return err
		}
	}
	rows := snapshot.Tables.FindingTrafficBindings
	if len(rows) > 0 && snapshot.FormatVersion < 3 {
		return ErrTaskArchiveFormatMismatch
	}
	for _, row := range rows {
		fid := row.FindingID
		if fid <= 0 {
			return errors.New("invalid archived evidence finding id")
		}
		sid, role := row.SnapshotID, row.Role
		if !allowed[sid] || !ValidTrafficRole(role) {
			return errors.New("invalid archived evidence binding")
		}
		var owned bool
		if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM findings WHERE id=$1 AND task_id=$2)`, fid, snapshot.TaskID).Scan(&owned); err != nil {
			return err
		}
		if !owned {
			return fmt.Errorf("evidence references finding outside archived task: %d", fid)
		}
	}
	if len(rows) > 0 {
		for _, row := range rows {
			if _, err = tx.Exec(`INSERT INTO finding_traffic_bindings(id,finding_id,snapshot_id,role,note,position,created_at) VALUES($1,$2,$3,$4,$5,$6,$7)`, row.ID, row.FindingID, row.SnapshotID, row.Role, row.Note, row.Position, row.CreatedAt); err != nil {
				return err
			}
		}
		_, err = tx.Exec(`UPDATE traffic_evidence_snapshots s SET unreferenced_at=NULL WHERE EXISTS(SELECT 1 FROM finding_traffic_bindings b WHERE b.snapshot_id=s.id)`)
	}
	return err
}
func AddFindingTrafficTx(tx *sql.Tx, findingID int64, prepared []PreparedTrafficEvidence) error {
	var position int
	if err := tx.QueryRow(`SELECT COALESCE(MAX(position)+1,0) FROM finding_traffic_bindings WHERE finding_id=$1`, findingID).Scan(&position); err != nil {
		return err
	}
	changed := false
	for _, item := range prepared {
		if err := InsertEvidenceSnapshotTx(tx, item.Snapshot); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE traffic_evidence_snapshots SET unreferenced_at=NULL WHERE id=$1`, item.Snapshot.ID); err != nil {
			return err
		}
		res, err := tx.Exec(`INSERT INTO finding_traffic_bindings(finding_id,snapshot_id,role,note,position)
VALUES($1,$2,$3,$4,$5) ON CONFLICT(finding_id,snapshot_id) DO NOTHING`, findingID, item.Snapshot.ID, item.Ref.Role, item.Ref.Note, position)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n > 0 {
			changed = true
			position++
		}
	}
	if changed {
		return bumpEvidenceVersionTx(tx, findingID)
	}
	return nil
}

func FindingTrafficTx(tx *sql.Tx, findingID int64) (*FindingTraffic, error) {
	out := &FindingTraffic{FindingID: findingID, Bindings: []FindingTrafficBinding{}}
	if err := tx.QueryRow(`SELECT evidence_version,report_evidence_version FROM findings WHERE id=$1`, findingID).Scan(&out.Version, &out.ReportVersion); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFindingNotFound
		}
		return nil, err
	}
	rows, err := tx.Query(`SELECT b.id,b.finding_id,b.snapshot_id,b.role,b.note,b.position,b.created_at,to_jsonb(s)
FROM finding_traffic_bindings b JOIN traffic_evidence_snapshots s ON s.id=b.snapshot_id WHERE b.finding_id=$1 ORDER BY b.position,b.id`, findingID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var b FindingTrafficBinding
		var raw []byte
		if err := rows.Scan(&b.ID, &b.FindingID, &b.SnapshotID, &b.Role, &b.Note, &b.Position, &b.CreatedAt, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &b.Snapshot); err != nil {
			return nil, err
		}
		out.Bindings = append(out.Bindings, b)
	}
	return out, rows.Err()
}

func (s *findingTrafficBindingStore) GetFindingTraffic(ctx context.Context, findingID int64) (out *FindingTraffic, err error) {
	err = WithEvidenceTx(ctx, s.db.DB, func(tx *sql.Tx) error { var e error; out, e = FindingTrafficTx(tx, findingID); return e })
	return
}

func (s *findingTrafficBindingStore) EditFindingTraffic(ctx context.Context, findingID, bindingID, version int64, role, note *string, remove bool, order []int64) error {
	if role != nil && !ValidTrafficRole(*role) {
		return errors.New("无效的流量用途")
	}
	return WithEvidenceTx(ctx, s.db.DB, func(tx *sql.Tx) error {
		if err := LockFindingEvidenceTx(tx, findingID, &version); err != nil {
			return err
		}
		if order != nil {
			current, err := FindingTrafficTx(tx, findingID)
			if err != nil {
				return err
			}
			if len(order) != len(current.Bindings) {
				return ErrEvidenceConflict
			}
			ids := map[int64]bool{}
			for _, b := range current.Bindings {
				ids[b.ID] = true
			}
			for position, id := range order {
				if !ids[id] {
					return ErrEvidenceConflict
				}
				delete(ids, id)
				if _, err := tx.Exec(`UPDATE finding_traffic_bindings SET position=$1 WHERE finding_id=$2 AND id=$3`, position, findingID, id); err != nil {
					return err
				}
			}
		} else {
			var res sql.Result
			var err error
			if remove {
				res, err = tx.Exec(`DELETE FROM finding_traffic_bindings WHERE finding_id=$1 AND id=$2`, findingID, bindingID)
			} else {
				res, err = tx.Exec(`UPDATE finding_traffic_bindings SET role=COALESCE($3,role),note=COALESCE($4,note) WHERE finding_id=$1 AND id=$2`, findingID, bindingID, role, note)
			}
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if n == 0 {
				return ErrEvidenceNotFound
			}
		}
		return bumpEvidenceVersionTx(tx, findingID)
	})
}
