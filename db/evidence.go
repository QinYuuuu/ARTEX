package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
)

var (
	ErrEvidenceConflict = errors.New("流量证据已变更，请刷新后重试")
	ErrFindingNotFound  = errors.New("漏洞不存在")
	ErrEvidenceNotFound = errors.New("流量证据不存在")
)

type TrafficRef = dto.TrafficRef

func NormalizeTrafficRefs(refs []TrafficRef) ([]TrafficRef, error) {
	out := make([]TrafficRef, 0, len(refs))
	seen := map[string]bool{}
	for _, ref := range refs {
		ref.TrafficID = strings.TrimSpace(ref.TrafficID)
		if ref.TrafficID == "" {
			return nil, errors.New("traffic_id 不能为空")
		}
		if ref.Role == "" {
			ref.Role = "supporting"
		}
		if !ValidTrafficRole(ref.Role) {
			return nil, fmt.Errorf("无效的流量用途 %q", ref.Role)
		}
		if !seen[ref.TrafficID] {
			out = append(out, ref)
			seen[ref.TrafficID] = true
		}
	}
	return out, nil
}

func ValidTrafficRole(role string) bool {
	return role == "baseline" || role == "proof" || role == "verification" || role == "supporting"
}

type TrafficEvidenceSnapshot = dto.TrafficEvidenceSnapshot

type PreparedTrafficEvidence struct {
	Ref      TrafficRef
	Snapshot TrafficEvidenceSnapshot
}

// NormalizeTrafficSnapshot makes the snapshot's text columns safe for PostgreSQL. URL and the
// head blocks come straight off the wire, so a target answering with a non-UTF-8
// header (a GBK `Content-Disposition: filename=…`, a NUL byte) would otherwise
// abort the INSERT and roll back the whole finding — losing a confirmed finding
// over a malformed response header. Applied before hashing so the ID always
// matches the bytes that actually land in the table.
func NormalizeTrafficSnapshot(s TrafficEvidenceSnapshot) TrafficEvidenceSnapshot {
	s.SourceTrafficID = cleanEvidenceText(s.SourceTrafficID)
	s.URL = cleanEvidenceText(s.URL)
	s.Method = cleanEvidenceText(s.Method)
	s.ContentType = cleanEvidenceText(s.ContentType)
	s.ReqHead = cleanEvidenceText(s.ReqHead)
	s.RespHead = cleanEvidenceText(s.RespHead)
	return s
}

func TrafficSnapshotID(snapshot TrafficEvidenceSnapshot) string {
	snapshot = NormalizeTrafficSnapshot(snapshot)
	snapshot.ID = ""
	snapshot.CreatedAt = time.Time{}
	raw, _ := json.Marshal(snapshot)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func cleanEvidenceText(s string) string {
	return strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "�")
}

// FindingEvidenceExport freezes the report and ordered evidence for one finding.
type FindingEvidenceExport struct {
	FindingID int64
	Report    string
	Traffic   *FindingTraffic
}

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

func (s *evidenceStore) withTx(ctx context.Context, fn func(bun.Tx) error) error {
	if s.db == nil {
		return errors.New("evidence database is not initialized")
	}
	return withEvidenceTx(ctx, s.db.Core, fn)
}

func (s *evidenceStore) WithLock(ctx context.Context, fn func() error) error {
	return s.withTx(ctx, func(bun.Tx) error { return fn() })
}

func (s *evidenceStore) Record(ctx context.Context, in RecordFindingInput, prepare func() ([]PreparedTrafficEvidence, error)) (out *RecordedFinding, err error) {
	err = s.withTx(ctx, func(tx bun.Tx) error {
		if err := lockTaskEvidence(ctx, tx, in.TaskID); err != nil {
			return err
		}
		prepared, err := prepare()
		if err != nil {
			return err
		}
		out, err = recordFinding(ctx, tx, in, prepared)
		return err
	})
	return
}

func (s *evidenceStore) Bind(ctx context.Context, findingID int64, prepare func() ([]PreparedTrafficEvidence, error)) (out *FindingTraffic, err error) {
	err = s.withTx(ctx, func(tx bun.Tx) error {
		if err := lockFindingEvidence(ctx, tx, findingID, nil); err != nil {
			return err
		}
		prepared, err := prepare()
		if err != nil {
			return err
		}
		if err := addFindingTraffic(ctx, tx, findingID, prepared); err != nil {
			return err
		}
		out, err = findingTraffic(ctx, tx, findingID)
		return err
	})
	return
}

func (s *evidenceStore) WithBinding(ctx context.Context, findingID, bindingID int64, fn func(FindingTrafficBinding) error) error {
	return s.withTx(ctx, func(tx bun.Tx) error {
		list, err := findingTraffic(ctx, tx, findingID)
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
	return s.withTx(ctx, func(tx bun.Tx) error {
		out := make([]FindingEvidenceExport, 0, len(findingIDs))
		for _, id := range findingIDs {
			list, err := findingTraffic(ctx, tx, id)
			if err != nil {
				return err
			}
			item := FindingEvidenceExport{FindingID: id, Traffic: list}
			if err := tx.NewSelect().Table("findings").Column("report").Where("id = ?", id).Scan(ctx, &item.Report); err != nil {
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
	return s.withTx(ctx, func(tx bun.Tx) error {
		bindings := tx.NewSelect().TableExpr("finding_traffic_bindings AS b").
			ColumnExpr("1").Where("b.snapshot_id = traffic_evidence_snapshots.id")
		if _, err := tx.NewUpdate().Table("traffic_evidence_snapshots").Set("unreferenced_at = ?", now).
			Where("unreferenced_at IS NULL").Where("NOT EXISTS (?)", bindings).Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.NewDelete().Table("traffic_evidence_snapshots").Where("unreferenced_at < ?", now.Add(-24*time.Hour)).
			Where("NOT EXISTS (?)", bindings).Exec(ctx); err != nil {
			return err
		}
		var hashes []string
		err := tx.NewSelect().Table("traffic_evidence_snapshots").Column("req_hash").
			Union(tx.NewSelect().Table("traffic_evidence_snapshots").Column("resp_hash")).Scan(ctx, &hashes)
		if err != nil {
			return err
		}
		refs := make(map[string]bool, len(hashes))
		for _, hash := range hashes {
			refs[hash] = true
		}
		return collectBodies(refs)
	})
}

// This lock covers the evidence filesystem as well as its SQL references. All
// processes sharing the database use it, including readers, exports and GC.
const FindingEvidenceLockKey int64 = 7337741004

// The store paths pass bun.Tx directly. The older exported helpers accept
// *sql.Tx, whose owner may not have published a shared DB (e.g. archive tools).
type evidenceTx interface {
	NewSelect() *bun.SelectQuery
	NewInsert() *bun.InsertQuery
	NewUpdate() *bun.UpdateQuery
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// Build queries only. No connection is opened and every query is bound
// explicitly to the SQL transaction supplied by the caller.
type sqlEvidenceTx struct {
	*sql.Tx
	queries *bun.DB
}

func legacyEvidenceTx(tx *sql.Tx) sqlEvidenceTx {
	return sqlEvidenceTx{tx, bun.NewDB(nil, pgdialect.New())}
}

func (t sqlEvidenceTx) NewSelect() *bun.SelectQuery { return t.queries.NewSelect().Conn(t.Tx) }
func (t sqlEvidenceTx) NewInsert() *bun.InsertQuery { return t.queries.NewInsert().Conn(t.Tx) }
func (t sqlEvidenceTx) NewUpdate() *bun.UpdateQuery { return t.queries.NewUpdate().Conn(t.Tx) }

func withEvidenceTx(ctx context.Context, core bun.IDB, fn func(bun.Tx) error) error {
	if core == nil {
		return errors.New("evidence database is not initialized")
	}
	run := func(tx bun.Tx) error {
		if _, err := tx.NewSelect().ColumnExpr("pg_advisory_xact_lock(?)", FindingEvidenceLockKey).Exec(ctx); err != nil {
			return err
		}
		return fn(tx)
	}
	switch tx := core.(type) {
	case bun.Tx:
		return run(tx)
	case *bun.Tx:
		return run(*tx)
	}
	return core.RunInTx(ctx, nil, func(_ context.Context, tx bun.Tx) error { return run(tx) })
}

func WithEvidenceTx(ctx context.Context, pool *sql.DB, fn func(*sql.Tx) error) error {
	return withEvidenceTx(ctx, bun.NewDB(pool, pgdialect.New()), func(tx bun.Tx) error { return fn(tx.Tx) })
}

// LockTaskEvidenceTx serializes writes with archive queueing (which locks the
// same task row). Once queued, its snapshot must not acquire new evidence.
func LockTaskEvidenceTx(tx *sql.Tx, taskID int64) error {
	return lockTaskEvidence(context.Background(), legacyEvidenceTx(tx), taskID)
}

func lockTaskEvidence(ctx context.Context, tx evidenceTx, taskID int64) error {
	if taskID == 0 {
		return nil
	}
	var deleted sql.NullTime
	if err := tx.NewSelect().Table("tasks").Column("deleted_at").Where("id = ?", taskID).For("UPDATE").Scan(ctx, &deleted); err != nil {
		return err
	}
	if deleted.Valid {
		return ErrTaskArchiveState
	}
	var state string
	err := tx.NewSelect().Table("task_archives").Column("state").Where("task_id = ?", taskID).Scan(ctx, &state)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil && state != "archive_failed" {
		return ErrTaskArchiveState
	}
	return nil
}

func LockFindingEvidenceTx(tx *sql.Tx, findingID int64, version *int64) error {
	return lockFindingEvidence(context.Background(), legacyEvidenceTx(tx), findingID, version)
}

func lockFindingEvidence(ctx context.Context, tx evidenceTx, findingID int64, version *int64) error {
	var taskID sql.NullInt64
	if err := tx.NewSelect().Table("findings").Column("task_id").Where("id = ?", findingID).Scan(ctx, &taskID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrFindingNotFound
		}
		return err
	}
	if err := lockTaskEvidence(ctx, tx, taskID.Int64); err != nil {
		return err
	}
	var current int64
	if err := tx.NewSelect().Table("findings").Column("evidence_version").Where("id = ?", findingID).For("UPDATE").Scan(ctx, &current); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrFindingNotFound
		}
		return err
	}
	if version != nil && *version != current {
		return ErrEvidenceConflict
	}
	return nil
}

func InsertEvidenceSnapshotTx(tx *sql.Tx, s TrafficEvidenceSnapshot) error {
	return insertEvidenceSnapshot(context.Background(), legacyEvidenceTx(tx).NewInsert(), s)
}

func insertEvidenceSnapshot(ctx context.Context, q *bun.InsertQuery, s TrafficEvidenceSnapshot) error {
	if s.ID != TrafficSnapshotID(s) {
		return errors.New("证据快照元数据哈希不匹配")
	}
	// The ID was computed over the normalized form; store those same bytes.
	id := s.ID
	s = NormalizeTrafficSnapshot(s)
	s.ID = id
	if s.CreatedAt.IsZero() {
		s.CreatedAt = time.Now().UTC()
	}
	if err := postgresTextError(s.ReqHash, s.RespHash); err != nil {
		return err
	}
	_, err := q.Model(&s).ModelTableExpr("traffic_evidence_snapshots").
		Column("id", "source_traffic_id", "captured_at", "url", "method", "status", "content_type", "req_head", "resp_head",
			"req_hash", "resp_hash", "req_len", "resp_len", "created_at").
		On("CONFLICT (id) DO NOTHING").Exec(ctx)
	return err
}

func bumpEvidenceVersionTx(ctx context.Context, tx evidenceTx, findingID int64) error {
	_, err := tx.NewUpdate().Table("findings").Set("evidence_version = evidence_version + 1").Where("id = ?", findingID).Exec(ctx)
	return err
}

func (d *DB) WithEvidenceTx(ctx context.Context, fn func(*sql.Tx) error) error {
	return withEvidenceTx(ctx, d.Core, func(tx bun.Tx) error { return fn(tx.Tx) })
}

type FindingTrafficBinding = dto.FindingTrafficBinding

type FindingTraffic = dto.FindingTraffic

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
	ctx := context.Background()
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
		if err = insertEvidenceSnapshot(ctx, d.db.Core.NewInsert().Conn(tx), v); err != nil {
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
		owned, err := d.db.Core.NewSelect().Conn(tx).Table("findings").
			Where("id = ?", fid).Where("task_id = ?", snapshot.TaskID).Exists(ctx)
		if err != nil {
			return err
		}
		if !owned {
			return fmt.Errorf("evidence references finding outside archived task: %d", fid)
		}
	}
	if len(rows) > 0 {
		for _, row := range rows {
			if err := postgresTextError(row.Note); err != nil {
				return err
			}
			if _, err = d.db.Core.NewInsert().Conn(tx).Model(&row).ModelTableExpr("finding_traffic_bindings").
				Column("id", "finding_id", "snapshot_id", "role", "note", "position", "created_at").Exec(ctx); err != nil {
				return err
			}
		}
		bound := d.db.Core.NewSelect().TableExpr("finding_traffic_bindings AS b").
			ColumnExpr("1").Where("b.snapshot_id = traffic_evidence_snapshots.id")
		_, err = d.db.Core.NewUpdate().Conn(tx).Table("traffic_evidence_snapshots").Set("unreferenced_at = NULL").
			Where("EXISTS (?)", bound).Exec(ctx)
	}
	return err
}

func AddFindingTrafficTx(tx *sql.Tx, findingID int64, prepared []PreparedTrafficEvidence) error {
	return addFindingTraffic(context.Background(), legacyEvidenceTx(tx), findingID, prepared)
}

func addFindingTraffic(ctx context.Context, tx evidenceTx, findingID int64, prepared []PreparedTrafficEvidence) error {
	var position int
	if err := tx.NewSelect().Table("finding_traffic_bindings").ColumnExpr("COALESCE(MAX(position)+1,0)").Where("finding_id = ?", findingID).Scan(ctx, &position); err != nil {
		return err
	}
	changed := false
	for _, item := range prepared {
		if err := insertEvidenceSnapshot(ctx, tx.NewInsert(), item.Snapshot); err != nil {
			return err
		}
		if _, err := tx.NewUpdate().Table("traffic_evidence_snapshots").Set("unreferenced_at = NULL").Where("id = ?", item.Snapshot.ID).Exec(ctx); err != nil {
			return err
		}
		if err := postgresTextError(item.Ref.Role, item.Ref.Note); err != nil {
			return err
		}
		values := map[string]any{"finding_id": findingID, "snapshot_id": item.Snapshot.ID,
			"role": item.Ref.Role, "note": item.Ref.Note, "position": position}
		res, err := tx.NewInsert().Table("finding_traffic_bindings").Model(&values).
			On("CONFLICT (finding_id,snapshot_id) DO NOTHING").Exec(ctx)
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
		return bumpEvidenceVersionTx(ctx, tx, findingID)
	}
	return nil
}

func FindingTrafficTx(tx *sql.Tx, findingID int64) (*FindingTraffic, error) {
	return findingTraffic(context.Background(), legacyEvidenceTx(tx), findingID)
}

func findingTraffic(ctx context.Context, tx evidenceTx, findingID int64) (*FindingTraffic, error) {
	out := &FindingTraffic{FindingID: findingID, Bindings: []FindingTrafficBinding{}}
	if err := tx.NewSelect().Table("findings").Column("evidence_version", "report_evidence_version").Where("id = ?", findingID).Scan(ctx, &out.Version, &out.ReportVersion); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFindingNotFound
		}
		return nil, err
	}
	err := tx.NewSelect().TableExpr("finding_traffic_bindings AS b").
		Column("b.id", "b.finding_id", "b.snapshot_id", "b.role", "b.note", "b.position", "b.created_at").
		ColumnExpr("to_jsonb(s) AS snapshot").
		Join("JOIN traffic_evidence_snapshots AS s ON s.id = b.snapshot_id").
		Where("b.finding_id = ?", findingID).Order("b.position", "b.id").Scan(ctx, &out.Bindings)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *findingTrafficBindingStore) GetFindingTraffic(ctx context.Context, findingID int64) (out *FindingTraffic, err error) {
	err = withEvidenceTx(ctx, s.db.Core, func(tx bun.Tx) error {
		var txErr error
		out, txErr = findingTraffic(ctx, tx, findingID)
		return txErr
	})
	return
}

func (s *findingTrafficBindingStore) EditFindingTraffic(ctx context.Context, findingID, bindingID, version int64, role, note *string, remove bool, order []int64) error {
	if role != nil && !ValidTrafficRole(*role) {
		return errors.New("无效的流量用途")
	}
	return withEvidenceTx(ctx, s.db.Core, func(tx bun.Tx) error {
		if err := lockFindingEvidence(ctx, tx, findingID, &version); err != nil {
			return err
		}
		if order != nil {
			current, err := findingTraffic(ctx, tx, findingID)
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
				if _, err := tx.NewUpdate().Table("finding_traffic_bindings").Set("position = ?", position).Where("finding_id = ?", findingID).Where("id = ?", id).Exec(ctx); err != nil {
					return err
				}
			}
		} else {
			var res sql.Result
			var err error
			if remove {
				res, err = tx.NewDelete().Table("finding_traffic_bindings").Where("finding_id = ?", findingID).Where("id = ?", bindingID).Exec(ctx)
			} else {
				if note != nil {
					if err := postgresTextError(*note); err != nil {
						return err
					}
				}
				res, err = tx.NewUpdate().Table("finding_traffic_bindings").Set("role = COALESCE(?,role)", role).
					Set("note = COALESCE(?,note)", note).Where("finding_id = ?", findingID).Where("id = ?", bindingID).Exec(ctx)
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
		return bumpEvidenceVersionTx(ctx, tx, findingID)
	})
}
