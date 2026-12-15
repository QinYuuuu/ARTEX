package db_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestEvidenceStoreTransactions(t *testing.T) {
	config := tests.StartPostgres(t)
	pg, err := db.Open(config.DSN) // Open applies the existing schema and seeds.
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pg.Close()) })
	connection, err := db.NewDB(t.Context(), config)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, connection.Close()) })
	store := db.NewEvidenceStoreWithDB(connection)
	task, err := db.NewTaskStoreWithDB(pg).CreateTaskWithOptions("evidence store", "local fixture", db.TaskCreateOptions{})
	require.NoError(t, err)
	input := db.RecordFindingInput{TaskID: task.ID, ExplorationID: task.ExplorationID, Summary: "fixture", Severity: "low"}
	ctx := t.Context()
	snapshot := db.TrafficEvidenceSnapshot{
		SourceTrafficID: "fixture", URL: "https://fixture.local/", Method: "GET", Status: 200,
		ReqHash: strings.Repeat("a", 64), RespHash: strings.Repeat("b", 64),
	}
	snapshot.ID = db.TrafficSnapshotID(snapshot)
	prepare := func() ([]db.PreparedTrafficEvidence, error) {
		return []db.PreparedTrafficEvidence{{Ref: db.TrafficRef{TrafficID: "fixture", Role: "proof"}, Snapshot: snapshot}}, nil
	}
	failure := errors.New("filesystem failure")
	_, err = store.Record(ctx, input, func() ([]db.PreparedTrafficEvidence, error) { return nil, failure })
	require.ErrorIs(t, err, failure)
	var count int
	require.NoError(t, pg.BunDB.DB.QueryRow(`SELECT count(*) FROM findings WHERE task_id=$1`, task.ID).Scan(&count))
	require.Zero(t, count)

	recorded, err := store.Record(ctx, input, prepare)
	require.NoError(t, err)
	require.EqualValues(t, 1, recorded.Traffic.Version)
	require.Len(t, recorded.Traffic.Bindings, 1)
	list, err := store.Bind(ctx, recorded.FindingID, prepare)
	require.NoError(t, err)
	require.EqualValues(t, 1, list.Version, "duplicate binding must not bump the version")
	require.Len(t, list.Bindings, 1)
	require.NoError(t, pg.BunDB.DB.QueryRow(`SELECT count(*) FROM notification_events WHERE finding_id=$1`, recorded.FindingID).Scan(&count))
	require.Equal(t, 1, count)

	require.NoError(t, store.WithBinding(ctx, recorded.FindingID, list.Bindings[0].ID, func(binding db.FindingTrafficBinding) error {
		require.Equal(t, snapshot.ID, binding.SnapshotID)
		return nil
	}))
	require.ErrorIs(t, store.WithBinding(ctx, recorded.FindingID, -1, func(db.FindingTrafficBinding) error {
		t.Fatal("callback called for absent binding")
		return nil
	}), db.ErrEvidenceNotFound)

	_, err = db.NewFindingStoreWithDB(pg).SetFindingReportVersionByNodeID(ctx, recorded.NodeID, "report", &list.Version)
	require.NoError(t, err)
	require.NoError(t, store.WithExport(ctx, []int64{recorded.FindingID}, func(exports []db.FindingEvidenceExport) error {
		require.Len(t, exports, 1)
		require.Equal(t, "report", exports[0].Report)
		require.Equal(t, list.Version, exports[0].Traffic.ReportVersion)
		require.Len(t, exports[0].Traffic.Bindings, 1)
		// A separate store on a different connection must observe the same advisory lock.
		short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		defer cancel()
		returnErr := db.NewEvidenceStoreWithDB(pg).WithLock(short, func() error {
			t.Fatal("writer entered during export")
			return nil
		})
		require.Error(t, returnErr)
		require.ErrorIs(t, short.Err(), context.DeadlineExceeded)
		return nil
	}))

	orphan := snapshot
	orphan.SourceTrafficID = "orphan"
	orphan.ReqHash, orphan.RespHash = strings.Repeat("c", 64), strings.Repeat("d", 64)
	orphan.ID = db.TrafficSnapshotID(orphan)
	bound, err := store.Bind(ctx, recorded.FindingID, func() ([]db.PreparedTrafficEvidence, error) {
		return []db.PreparedTrafficEvidence{{Ref: db.TrafficRef{TrafficID: orphan.SourceTrafficID, Role: "proof"}, Snapshot: orphan}}, nil
	})
	require.NoError(t, err)
	require.Len(t, bound.Bindings, 2)
	bindings := db.NewFindingTrafficBindingStoreWithDB(connection)
	require.NoError(t, bindings.EditFindingTraffic(ctx, recorded.FindingID, bound.Bindings[1].ID, bound.Version, nil, nil, true, nil))
	now := time.Now()
	require.NoError(t, store.Collect(ctx, now, func(refs map[string]bool) error {
		require.True(t, refs[orphan.ReqHash], "new orphan must receive a grace period")
		return nil
	}))
	err = store.Collect(ctx, now.Add(25*time.Hour), func(refs map[string]bool) error {
		require.True(t, refs[snapshot.ReqHash])
		require.True(t, refs[snapshot.RespHash])
		require.False(t, refs[orphan.ReqHash])
		return failure
	})
	require.ErrorIs(t, err, failure)
	require.NoError(t, pg.BunDB.DB.QueryRow(`SELECT count(*) FROM traffic_evidence_snapshots WHERE id=$1`, orphan.ID).Scan(&count))
	require.Equal(t, 1, count, "failed filesystem collection must roll back metadata deletion")
	require.NoError(t, store.Collect(ctx, now.Add(25*time.Hour), func(map[string]bool) error { return nil }))
	require.NoError(t, pg.BunDB.DB.QueryRow(`SELECT count(*) FROM traffic_evidence_snapshots WHERE id=$1`, orphan.ID).Scan(&count))
	require.Zero(t, count)
}

func TestEvidenceStoreFindingAndNotificationAtomicity(t *testing.T) {
	config := tests.StartPostgres(t)
	pg, err := db.Open(config.DSN)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pg.Close()) })
	connection, err := db.NewDB(t.Context(), config)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, connection.Close()) })
	store := db.NewEvidenceStoreWithDB(connection)
	task, err := db.NewTaskStoreWithDB(pg).CreateTaskWithOptions("atomic finding", "local fixture", db.TaskCreateOptions{})
	require.NoError(t, err)
	ctx := t.Context()
	input := db.RecordFindingInput{TaskID: task.ID, ExplorationID: task.ExplorationID, Summary: "fixture", Severity: "low"}
	before := map[string]int{}
	for _, table := range []string{"findings", "exploration_nodes", "notification_events"} {
		var count int
		require.NoError(t, pg.BunDB.DB.QueryRow(`SELECT count(*) FROM `+table).Scan(&count))
		before[table] = count
	}

	// Binding fails after finding and notification inserts: all writes must roll back.
	_, err = store.Record(ctx, input, func() ([]db.PreparedTrafficEvidence, error) {
		return []db.PreparedTrafficEvidence{{Snapshot: db.TrafficEvidenceSnapshot{ID: "invalid"}}}, nil
	})
	require.Error(t, err)
	for table, expected := range before {
		var count int
		require.NoError(t, pg.BunDB.DB.QueryRow(`SELECT count(*) FROM `+table).Scan(&count))
		require.Equal(t, expected, count, table)
	}

	// A notification-only failure must leave the transaction usable for finding writes.
	_, err = pg.BunDB.DB.Exec(`CREATE FUNCTION reject_evidence_notification() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'notification fixture failure'; END $$`)
	require.NoError(t, err)
	_, err = pg.BunDB.DB.Exec(`CREATE TRIGGER reject_evidence_notification BEFORE INSERT ON notification_events FOR EACH ROW EXECUTE FUNCTION reject_evidence_notification()`)
	require.NoError(t, err)
	recorded, err := store.Record(ctx, input, func() ([]db.PreparedTrafficEvidence, error) { return nil, nil })
	require.NoError(t, err)
	require.Positive(t, recorded.FindingID)
	require.Positive(t, recorded.NodeID)
	finding, err := db.NewFindingStoreWithDB(pg).GetFinding(recorded.FindingID)
	require.NoError(t, err)
	require.Equal(t, "fixture", finding.Summary)
	var count int
	require.NoError(t, pg.BunDB.DB.QueryRow(`SELECT count(*) FROM notification_events`).Scan(&count))
	require.Zero(t, count)
}

func TestEvidenceStoreRequiresDatabase(t *testing.T) {
	store := db.NewEvidenceStoreWithDB(nil)
	require.Error(t, store.WithLock(t.Context(), func() error {
		t.Fatal("callback called without a database")
		return nil
	}))
}
