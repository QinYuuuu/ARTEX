package traffic

import (
	"errors"
	"fmt"
	"testing"

	mocksqlite "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/store/database/sqlite"
	mockfiles "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/store/file/traffic"
	trafficfile "github.com/Autumn-27/artex/builder/store/file/traffic"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestDeleteHostsExactReportsTreeRemovalFailure(t *testing.T) {
	hosts := []string{"api.example.com"}
	exchanges := mocksqlite.NewMockExchangeStore(t)
	tx := mocksqlite.NewMockDeleteStage(t)
	files := mockfiles.NewMockStore(t)
	partial := mockfiles.NewMockDeleteStage(t)
	failure := errors.New("rename failed")
	conflict := errors.New("restore failed")
	mock.InOrder(
		exchanges.EXPECT().StageDeleteExact(hosts).Return(tx, nil).Once(),
		tx.EXPECT().Deleted().Return(1).Once(),
		files.EXPECT().StageHosts(hosts, &trafficfile.Recovery{Hosts: hosts}).Return(partial, failure).Once(),
		tx.EXPECT().Rollback().Return(nil).Once(),
		partial.EXPECT().Rollback().Return(conflict).Once(),
	)
	tr := &recorder{exchanges: exchanges, files: files}
	n, err := tr.DeleteHostsExact(hosts)
	require.Zero(t, n)
	require.ErrorIs(t, err, failure)
	require.ErrorIs(t, err, conflict)
	require.True(t, tr.wmu.TryLock())
	tr.wmu.Unlock()
}

func TestArchiveStageUnlocksAfterRollbackOrCommitFailure(t *testing.T) {
	for _, commit := range []bool{false, true} {
		t.Run(fmt.Sprintf("commit=%v", commit), func(t *testing.T) {
			hosts := []string{"host"}
			index := mocksqlite.NewMockExchangeStore(t)
			tx := mocksqlite.NewMockDeleteStage(t)
			files := mockfiles.NewMockStore(t)
			trees := mockfiles.NewMockDeleteStage(t)
			r := &recorder{exchanges: index, files: files}
			index.EXPECT().StageDeleteExact(hosts).Return(tx, nil).Once()
			tx.EXPECT().Deleted().Return(2).Once()
			files.EXPECT().StageHosts(hosts, &trafficfile.Recovery{Hosts: hosts, ArchiveID: 12, TaskID: 34}).Return(trees, nil).Once()
			stage, err := r.StageDeleteHostsExactForArchive([]string{"host", "host"}, 12, 34)
			require.NoError(t, err)
			require.EqualValues(t, 2, stage.Deleted())
			require.False(t, r.wmu.TryLock())
			restore := trees.EXPECT().Rollback().Return(nil).Once()
			if commit {
				failure := errors.New("commit failed")
				mock.InOrder(tx.EXPECT().Commit().Return(failure).Once(), restore)
				require.ErrorIs(t, stage.Commit(), failure)
			} else {
				mock.InOrder(tx.EXPECT().Rollback().Return(nil).Once(), restore)
				require.NoError(t, stage.Rollback())
			}
			require.NoError(t, stage.Rollback())
			require.True(t, r.wmu.TryLock())
			r.wmu.Unlock()
		})
	}
}

func TestDeleteExactCommitsBeforeCollection(t *testing.T) {
	index := mocksqlite.NewMockExchangeStore(t)
	tx := mocksqlite.NewMockDeleteStage(t)
	files := mockfiles.NewMockStore(t)
	trees := mockfiles.NewMockDeleteStage(t)
	refs := mocksqlite.NewMockBlobRefStore(t)
	db := mocksqlite.NewMockIndexMaintenance(t)
	pass := mocksqlite.NewMockReclamation(t)
	r := &recorder{exchanges: index, files: files, refs: refs, db: db}
	hosts := []string{"host"}
	live := map[string]struct{}{"hash": {}}
	mock.InOrder(
		index.EXPECT().StageDeleteExact(hosts).Return(tx, nil).Once(),
		tx.EXPECT().Deleted().Return(2).Once(),
		files.EXPECT().StageHosts(hosts, &trafficfile.Recovery{Hosts: hosts}).Return(trees, nil).Once(),
		tx.EXPECT().Commit().Return(nil).Once(),
		refs.EXPECT().Hashes().Return(live, nil).Once(),
		index.EXPECT().HasLegacy().Return(true, nil).Once(),
		files.EXPECT().LegacyBlobRefs(live).Return(nil).Once(),
		files.EXPECT().CollectBlobs(live).Return(nil).Once(),
	)
	trees.EXPECT().Commit().Return(nil).Once()
	mock.InOrder(
		db.EXPECT().BeginReclamation(mock.Anything).Return(pass, nil).Once(),
		pass.EXPECT().Step(mock.Anything).Return(false, nil).Once(),
		pass.EXPECT().Checkpoint(mock.Anything).Return(nil).Once(),
		pass.EXPECT().Close().Return(nil).Once(),
	)
	n, err := r.DeleteHostsExact(hosts)
	r.close()
	require.NoError(t, err)
	require.EqualValues(t, 2, n)
	require.True(t, r.wmu.TryLock())
	r.wmu.Unlock()
}

func TestDeleteHostRestoresFilesOnFailure(t *testing.T) {
	index := mocksqlite.NewMockExchangeStore(t)
	tx := mocksqlite.NewMockDeleteStage(t)
	files := mockfiles.NewMockStore(t)
	trees := mockfiles.NewMockDeleteStage(t)
	r := &recorder{exchanges: index, files: files}
	hosts := []string{"a.test", "b.test"}
	failure := errors.New("commit failed")
	mock.InOrder(
		index.EXPECT().MatchingHosts(".test").Return(hosts, nil).Once(),
		index.EXPECT().StageDeleteHost(".test").Return(tx, nil).Once(),
		tx.EXPECT().Deleted().Return(2).Once(),
		files.EXPECT().StageHosts(hosts, (*trafficfile.Recovery)(nil)).Return(trees, nil).Once(),
		tx.EXPECT().Commit().Return(failure).Once(),
		trees.EXPECT().Rollback().Return(nil).Once(),
		tx.EXPECT().Rollback().Return(nil).Once(),
	)
	n, err := r.DeleteHost(".test")
	require.ErrorIs(t, err, failure)
	require.Zero(t, n)
}

func TestDeleteAllSweepsOrphansBeforeCompaction(t *testing.T) {
	index := mocksqlite.NewMockExchangeStore(t)
	tx := mocksqlite.NewMockDeleteStage(t)
	files := mockfiles.NewMockStore(t)
	refs := mocksqlite.NewMockBlobRefStore(t)
	db := mocksqlite.NewMockIndexMaintenance(t)
	r := &recorder{exchanges: index, files: files, refs: refs, db: db}
	hosts := []string{"orphan", "live"}
	mock.InOrder(
		files.EXPECT().IndexBytes().Return(99).Once(),
		files.EXPECT().AllHostTrees().Return(hosts, nil).Once(),
		index.EXPECT().StageDeleteAll().Return(tx, nil).Once(),
		tx.EXPECT().Deleted().Return(1).Once(),
		files.EXPECT().StageAll(hosts).Return(nil, nil).Once(),
		tx.EXPECT().Commit().Return(nil).Once(),
		refs.EXPECT().Hashes().Return(nil, nil).Once(),
		index.EXPECT().HasLegacy().Return(false, nil).Once(),
		files.EXPECT().CollectBlobs(map[string]struct{}(nil)).Return(nil).Once(),
		db.EXPECT().CompactIndex(mock.Anything).Return(nil).Once(),
		files.EXPECT().IndexBytes().Return(10).Once(),
		tx.EXPECT().Rollback().Return(nil).Once(),
	)
	n, reclaimed, err := r.DeleteAll()
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.EqualValues(t, 89, reclaimed)
}
