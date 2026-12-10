package db

import (
	"database/sql"
	"errors"
	"fmt"

	"github.com/Autumn-27/artex/common/dto"
)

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
