package sqlite

import (
	"testing"

	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func openTrafficDB(t *testing.T) *DB {
	t.Helper()
	db, err := Open(t.Context(), config.SQLite{Path: ":memory:"})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	return db
}

// Each fixture has one distinct blob per exchange and one indexed text.
func checkTrafficRows(t *testing.T, db *DB, want int) {
	t.Helper()
	for _, table := range []string{"exchanges", "exchange_bodies", "blob_refs", "ex_fts"} {
		var n int
		require.NoError(t, db.BunDB.QueryRowContext(t.Context(), "SELECT count(*) FROM "+table).Scan(&n))
		require.Equal(t, want, n, table)
	}
}

func TestTrafficStores(t *testing.T) {
	db := openTrafficDB(t)
	exchanges, bodies := NewExchangeStore(db), NewExchangeBodyStore(db)
	refs := NewBlobRefStore(db)
	a := Exchange{ID: "a", TS: 2, Host: "a.test", ReqHead: "before\x00after", ReqBody: []byte{0, 255},
		RespBody: []byte("alpha"), ReqBlob: "shared", RespBlob: "shared"}
	b := Exchange{ID: "b", TS: 1, Host: "b.test", RespBody: []byte("bravo"), RespBlob: "shared"}
	require.NoError(t, exchanges.Record(a, "alpha"))
	archive := []Exchange{{ID: a.ID, Host: "ignored"}, b}
	n, err := exchanges.Import(archive)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	n, err = exchanges.Import(archive)
	require.NoError(t, err)
	require.Zero(t, n)
	checkTrafficRows(t, db, 2)

	row, err := bodies.Get(t.Context(), a.ID)
	require.NoError(t, err)
	require.True(t, row.HasBody)
	require.Equal(t, a, row.Exchange)
	var items []Exchange
	require.NoError(t, bodies.ForHosts([]string{a.Host, b.Host}, func(row StoredExchange) error {
		items = append(items, row.Exchange)
		return nil
	}))
	require.Equal(t, []Exchange{b, a}, items)
	rows, err := exchanges.Query("", "", "", "bravo", 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, b.ID, rows[0].ID)

	stage, err := exchanges.StageDeleteExact([]string{a.Host, b.Host})
	require.NoError(t, err)
	require.EqualValues(t, 2, stage.Deleted())
	require.NoError(t, stage.Rollback())
	checkTrafficRows(t, db, 2)
	stage, err = exchanges.StageDeleteHost("a.te")
	require.NoError(t, err)
	require.EqualValues(t, 1, stage.Deleted())
	require.NoError(t, stage.Commit())
	checkTrafficRows(t, db, 1)
	hashes, err := refs.Hashes()
	require.NoError(t, err)
	require.Contains(t, hashes, "shared")
	stage, err = exchanges.StageDeleteAll()
	require.NoError(t, err)
	require.NoError(t, stage.Commit())
	checkTrafficRows(t, db, 0)
}

func TestRecordReplacesDependentRows(t *testing.T) {
	db := openTrafficDB(t)
	store := NewExchangeStore(db)
	require.NoError(t, store.Record(Exchange{ID: "a", ReqBlob: "old"}, "original"))
	require.NoError(t, store.Record(Exchange{ID: "a", RespBlob: "new"}, "replacement"))
	checkTrafficRows(t, db, 1)
	hashes, err := NewBlobRefStore(db).Hashes()
	require.NoError(t, err)
	require.Equal(t, map[string]struct{}{"new": {}}, hashes)
	rows, err := store.Query("", "", "", "original", 0, 10)
	require.NoError(t, err)
	require.Empty(t, rows)
}

func TestTrafficBatchRollback(t *testing.T) {
	db := openTrafficDB(t)
	store := NewExchangeStore(db)
	items := []Exchange{
		{ID: "a", Host: "a.test", ReqBlob: "one", ReqHead: "first"},
		{ID: "b", Host: "b.test", ReqBlob: "two", ReqHead: "second"},
	}
	_, err := db.BunDB.ExecContext(t.Context(), `CREATE TRIGGER fail_insert BEFORE INSERT ON blob_refs
		WHEN NEW.exchange_id='b' BEGIN SELECT RAISE(ABORT, 'insert failed'); END`)
	require.NoError(t, err)
	_, err = store.Import(items)
	require.ErrorContains(t, err, "insert failed")
	checkTrafficRows(t, db, 0)
	_, err = db.BunDB.ExecContext(t.Context(), "DROP TRIGGER fail_insert")
	require.NoError(t, err)
	_, err = store.Import(items)
	require.NoError(t, err)
	_, err = db.BunDB.ExecContext(t.Context(), `CREATE TRIGGER fail_delete BEFORE DELETE ON exchanges
		WHEN OLD.id='b' BEGIN SELECT RAISE(ABORT, 'delete failed'); END`)
	require.NoError(t, err)
	stage, err := store.StageDeleteExact([]string{"a.test", "b.test"})
	require.ErrorContains(t, err, "delete failed")
	require.Nil(t, stage)
	checkTrafficRows(t, db, 2)
}
