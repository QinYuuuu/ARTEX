package sqlite

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func openFileIndex(t *testing.T, dir string) (*DB, error) {
	t.Helper()
	db, err := Open(t.Context(), config.SQLite{Path: filepath.Join(dir, "_index", "index.sqlite")})
	if err == nil {
		t.Cleanup(func() { require.NoError(t, db.Close()) })
	}
	return db, err
}

func bulkRecord(t *testing.T, db *DB, host string, n, size int) {
	t.Helper()
	store := NewExchangeStore(db)
	body := bytes.Repeat([]byte("A"), size)
	for i := range n {
		item := Exchange{ID: fmt.Sprintf("%s-%d", host, i), Host: host, RespBody: body, RespLen: size}
		require.NoError(t, store.Record(item, host))
	}
}

func indexBytes(t *testing.T, dir string) int64 {
	t.Helper()
	var total int64
	for _, suffix := range []string{"", "-wal", "-shm"} {
		st, err := os.Stat(filepath.Join(dir, "_index", "index.sqlite"+suffix))
		if os.IsNotExist(err) && suffix != "" {
			continue
		}
		require.NoError(t, err)
		total += st.Size()
	}
	return total
}

func deleteAndReclaim(t *testing.T, db *DB, host string) (int64, error) {
	t.Helper()
	stage, err := NewExchangeStore(db).StageDeleteExact([]string{host})
	require.NoError(t, err)
	require.NoError(t, stage.Commit())
	pass, err := db.BeginReclamation(t.Context())
	require.NoError(t, err)
	defer pass.Close()
	for range 512 {
		progress, err := pass.Step(t.Context())
		require.NoError(t, err)
		if !progress {
			return stage.Deleted(), pass.Checkpoint(t.Context())
		}
	}
	t.Fatal("index reclamation did not converge")
	return 0, nil
}

func purgeIndex(t *testing.T, db *DB, want int64) {
	t.Helper()
	stage, err := NewExchangeStore(db).StageDeleteAll()
	require.NoError(t, err)
	require.Equal(t, want, stage.Deleted())
	require.NoError(t, stage.Commit())
	require.NoError(t, db.CompactIndex(t.Context()))
}

func TestNewIndexEnablesIncrementalVacuum(t *testing.T) {
	dir := t.TempDir()
	tr, err := openFileIndex(t, dir)
	require.NoError(t, err)
	if !tr.IncrementalVacuum() {
		t.Fatal("新建索引库未启用增量回收")
	}
	var mode int
	if err := tr.BunDB.DB.QueryRow(`PRAGMA auto_vacuum`).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	const incremental = 2
	if mode != incremental {
		t.Fatalf("auto_vacuum=%d，应为 %d", mode, incremental)
	}
}

// TestDeleteReclaimsIndexSpace is the regression: deleting traffic used to leave
// index.sqlite at its high-water mark forever, because SQLite only chains freed
// pages onto its freelist and nothing ever returned them to the filesystem.
func TestDeleteReclaimsIndexSpace(t *testing.T) {
	dir := t.TempDir()
	tr, err := openFileIndex(t, dir)
	require.NoError(t, err)
	const host = "bulk.example.com"
	// 30 × 200KB stays under maxInlineBody, so every body lands in the database
	// itself rather than the blob store — that is where the growth was invisible.
	bulkRecord(t, tr, host, 30, 200*1024)
	grown := indexBytes(t, dir)
	if grown < 5<<20 {
		t.Fatalf("索引只有 %d 字节，样本不足以验证回收", grown)
	}

	if n, err := deleteAndReclaim(t, tr, host); err != nil || n != 30 {
		t.Fatalf("DeleteHostsExact=(%d,%v)，应为 (30,nil)", n, err)
	}

	after := indexBytes(t, dir)
	if after > grown/4 {
		t.Fatalf("删除后索引仍占 %d 字节（删除前 %d），空间没有还给文件系统", after, grown)
	}
	// A handful of pages incremental_vacuum could not move to the end of the file
	// is a normal residual; the ~1500 that the deletion freed must be gone.
	var free int
	if err := tr.BunDB.DB.QueryRow(`PRAGMA freelist_count`).Scan(&free); err != nil {
		t.Fatal(err)
	}
	if free > 64 {
		t.Fatalf("仍有 %d 个空闲页未回收", free)
	}
}

// TestReclaimMergesFTSTombstones covers the second half of the leak: ex_fts is a
// contentless_delete index, so a DELETE only writes tombstones. Without a merge
// the index keeps growing on every deletion — deleting traffic made it bigger.
func TestReclaimMergesFTSTombstones(t *testing.T) {
	dir := t.TempDir()
	tr, err := openFileIndex(t, dir)
	require.NoError(t, err)
	// Deleted in batches, which is what leaves tombstones spread over many
	// segments rather than emptying the index in one shot.
	for round := 0; round < 4; round++ {
		host := fmt.Sprintf("fts%d.example.com", round)
		for i := 0; i < 20; i++ {
			require.NoError(t, NewExchangeStore(tr).Record(Exchange{ID: fmt.Sprint(i), Host: host}, strings.Repeat("secret token 中文正文 padding ", 200)))
		}
		if _, err := deleteAndReclaim(t, tr, host); err != nil {
			t.Fatal(err)
		}
	}

	var exchanges, segments int
	if err := tr.BunDB.DB.QueryRow(`SELECT COUNT(*) FROM exchanges`).Scan(&exchanges); err != nil {
		t.Fatal(err)
	}
	if err := tr.BunDB.DB.QueryRow(`SELECT COUNT(*) FROM ex_fts_data`).Scan(&segments); err != nil {
		t.Fatal(err)
	}
	if exchanges != 0 {
		t.Fatalf("还剩 %d 条流量", exchanges)
	}
	// A fully merged, empty contentless index keeps only its structure rows.
	if segments > 8 {
		t.Fatalf("全文索引残留 %d 行段数据，tombstone 未被合并回收", segments)
	}
}

// TestReclaimOnLegacyIndexIsHarmless covers installs created before
// auto_vacuum=incremental became the default: incremental_vacuum is a silent
// no-op there, so reclamation must report the situation and finish rather than
// spin or fail. Only a full compaction can convert such a file.
func TestReclaimOnLegacyIndexIsHarmless(t *testing.T) {
	dir := t.TempDir()
	legacy := openLegacyIndex(t, dir)
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}

	tr, err := openFileIndex(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	if tr.IncrementalVacuum() {
		t.Fatal("旧库不应报告已启用增量回收")
	}

	const host = "legacy.example.com"
	bulkRecord(t, tr, host, 8, 200*1024)
	if n, err := deleteAndReclaim(t, tr, host); err != nil || n != 8 {
		t.Fatalf("DeleteHostsExact=(%d,%v)，应为 (8,nil)", n, err)
	}

	// The freelist stays populated: that is the whole reason a compaction entry
	// point is needed for pre-existing databases.
	var free int
	if err := tr.BunDB.DB.QueryRow(`PRAGMA freelist_count`).Scan(&free); err != nil {
		t.Fatal(err)
	}
	if free == 0 {
		t.Fatal("旧库居然回收了空闲页，说明测试没有真的构造出旧库")
	}
}

func TestDeleteAllPurgesAndCompacts(t *testing.T) {
	dir := t.TempDir()
	tr, err := openFileIndex(t, dir)
	require.NoError(t, err)
	bulkRecord(t, tr, "a.example.com", 10, 200*1024)
	bulkRecord(t, tr, "b.example.com", 10, 200*1024)
	store := NewExchangeStore(tr)
	require.NoError(t, store.Record(Exchange{ID: "text", Host: "c.example.com", RespBlob: "hash"}, strings.Repeat("token ", 500)))
	grown := indexBytes(t, dir)
	require.Greater(t, grown, int64(5<<20))
	purgeIndex(t, tr, 21)
	require.Less(t, indexBytes(t, dir), grown/8)
	checkTrafficRows(t, tr, 0)
	bulkRecord(t, tr, "after.example.com", 1, 1024)
	n, err := store.Count()
	require.NoError(t, err)
	require.Equal(t, 1, n)
}

// TestDeleteAllConvertsLegacyIndex is why the purge compacts rather than just
// deleting: auto_vacuum cannot be switched on after the fact except through a
// VACUUM, and an emptied index is the cheapest place to pay for one. After this,
// ordinary deletions reclaim space on their own.
func TestDeleteAllConvertsLegacyIndex(t *testing.T) {
	dir := t.TempDir()
	old := openLegacyIndex(t, dir)
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	tr, err := openFileIndex(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	if tr.IncrementalVacuum() {
		t.Fatal("旧库不应报告已启用增量回收")
	}

	bulkRecord(t, tr, "legacy.example.com", 10, 200*1024)
	purgeIndex(t, tr, 10)
	if !tr.IncrementalVacuum() {
		t.Fatal("清空后旧库未被转换为增量回收模式")
	}

	// The converted database now reclaims on an ordinary host deletion.
	bulkRecord(t, tr, "again.example.com", 10, 200*1024)
	grown := indexBytes(t, dir)
	if _, err := deleteAndReclaim(t, tr, "again.example.com"); err != nil {
		t.Fatal(err)
	}
	if after := indexBytes(t, dir); after > grown/4 {
		t.Fatalf("转换后普通删除仍未回收：%d 字节（删除前 %d）", after, grown)
	}
}
