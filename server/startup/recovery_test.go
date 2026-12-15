package startup

import (
	"context"
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/tests"
	appconfig "github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestRecoveryRequiresPreparedDatabase(t *testing.T) {
	require.Nil(t, db.GetDB())
	require.ErrorIs(t, RecoverInterruptedRetests(t.Context()), db.ErrDBUninitialized)
}

func TestStartupRecoveryIsExplicit(t *testing.T) {
	config := tests.StartPostgres(t)
	t.Setenv("ARTEX_PG_DSN", config.DSN)
	t.Cleanup(func() { require.NoError(t, db.CloseDB()) })
	require.NoError(t, db.InitDB(&appconfig.Config{Database: appconfig.Database{DSN: config.DSN}}))
	require.ErrorIs(t, RecoverInterruptedRetests(t.Context()), db.ErrDBUninitialized)
	require.NoError(t, db.MigrateDB(t.Context()))
	pg := db.GetDB()
	ids := make(map[string]int64)
	for _, status := range []string{"pending", "running", "completed", "failed", "stopped"} {
		finding, err := db.NewFindingStoreWithDB(pg).AddFinding(0, 0, "startup-fixture", status, "info", "summary", "evidence", "fixture", nil)
		require.NoError(t, err)
		var id int64
		require.NoError(t, pg.BunDB.DB.QueryRow(`INSERT INTO finding_retests (finding_id, status, snapshot, error)
VALUES ($1, $2, '{}', 'existing error') RETURNING id`, finding, status).Scan(&id))
		ids[status] = id
	}

	// Connection reuse, migration and Store construction must not reset live work.
	require.NoError(t, db.InitDB(&appconfig.Config{Database: appconfig.Database{DSN: config.DSN}}))
	require.NoError(t, db.MigrateDB(t.Context()))
	for range 2 {
		require.NotNil(t, db.NewFindingRetestStore())
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, RecoverInterruptedRetests(ctx), context.Canceled)
	for status, id := range ids {
		var actual string
		require.NoError(t, pg.BunDB.DB.QueryRow("SELECT status FROM finding_retests WHERE id=$1", id).Scan(&actual))
		require.Equal(t, status, actual)
	}

	require.NoError(t, RecoverInterruptedRetests(t.Context()))
	finished := make(map[int64]time.Time)
	for status, id := range ids {
		var actual, message string
		var finishedAt *time.Time
		require.NoError(t, pg.BunDB.DB.QueryRow("SELECT status, error, finished_at FROM finding_retests WHERE id=$1", id).Scan(&actual, &message, &finishedAt))
		if status == "pending" || status == "running" {
			require.Equal(t, "stopped", actual)
			require.Equal(t, "服务重启，复测已中断，请重新发起", message)
			require.NotNil(t, finishedAt)
			finished[id] = *finishedAt
		} else {
			require.Equal(t, status, actual)
			require.Equal(t, "existing error", message)
			require.Nil(t, finishedAt)
		}
	}
	require.NoError(t, RecoverInterruptedRetests(t.Context()))
	for id, expected := range finished {
		var actual time.Time
		require.NoError(t, pg.BunDB.DB.QueryRow("SELECT finished_at FROM finding_retests WHERE id=$1", id).Scan(&actual))
		require.True(t, expected.Equal(actual), "repeated recovery must preserve terminal history")
	}
}
