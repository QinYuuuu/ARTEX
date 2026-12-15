package traffic

import (
	"errors"
	"fmt"
	"testing"

	mocksqlite "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/store/database/sqlite"
	mockfiles "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/store/file/traffic"
	"github.com/Autumn-27/artex/builder/store/database/sqlite"
	trafficfile "github.com/Autumn-27/artex/builder/store/file/traffic"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestArchiveRoundTripPreservesManifestAndBlobOrder(t *testing.T) {
	files := mockfiles.NewMockStore(t)
	bodies := mocksqlite.NewMockExchangeBodyStore(t)
	index := mocksqlite.NewMockExchangeStore(t)
	r := &recorder{files: files, bodies: bodies, exchanges: index}
	dir := t.TempDir()
	row := sqlite.Exchange{ID: "one", Host: "host", ReqBlob: "z", RespBlob: "a", ReqBody: []byte("preview")}
	blobs := []string{"a", "z"}
	var manifest []byte
	mock.InOrder(
		files.EXPECT().PrepareArchive(dir).Return(nil).Once(),
		bodies.EXPECT().ForHosts([]string{"host"}, mock.Anything).RunAndReturn(func(_ []string, visit func(sqlite.StoredExchange) error) error {
			require.False(t, r.wmu.TryLock())
			return visit(sqlite.StoredExchange{Exchange: row, HasBody: true})
		}).Once(),
		files.EXPECT().ExportBlobs(dir, blobs).Return(nil).Once(),
		files.EXPECT().WriteManifest(dir, mock.Anything).Run(func(_ string, raw []byte) { manifest = raw }).Return(nil).Once(),
	)
	n, err := r.ExportHosts([]string{" HOST ", "host", ""}, dir)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.JSONEq(t, `{"version":1,"exchanges":[{"id":"one","ts":0,"host":"host","method":"","url_template":"","url":"","status":0,"content_type":"","req_len":0,"resp_len":0,"req_head":"","req_body":"cHJldmlldw==","req_blob":"z","resp_head":"","resp_blob":"a"}],"blobs":["a","z"]}`, string(manifest))
	for _, want := range []int64{1, 0} {
		mock.InOrder(
			files.EXPECT().ReadManifest(dir).Return(manifest, nil).Once(),
			files.EXPECT().ImportBlobs(dir, blobs).Return(nil).Once(),
			index.EXPECT().Import([]sqlite.Exchange{row}).Return(want, nil).Once(),
		)
		n, err = r.ImportArchive(dir)
		require.NoError(t, err)
		require.Equal(t, want, n)
	}
}

func TestRecoverHostDeleteStages(t *testing.T) {
	for _, archive := range []bool{true, false} {
		for _, committed := range []bool{true, false} {
			t.Run(fmt.Sprintf("archive=%v/committed=%v", archive, committed), func(t *testing.T) {
				files := mockfiles.NewMockStore(t)
				index := mocksqlite.NewMockExchangeStore(t)
				trees := mockfiles.NewMockDeleteStage(t)
				hosts := []string{"host"}
				journal := trafficfile.PendingStage{Recovery: trafficfile.Recovery{Hosts: hosts}, Stage: trees}
				if archive {
					journal.ArchiveID = 17
					journal.TaskID = 42
				} else {
					index.EXPECT().HostsEmpty(hosts).Return(committed, nil).Once()
				}
				files.EXPECT().PendingStages().Return([]trafficfile.PendingStage{journal}, nil).Once()
				r := &recorder{files: files, exchanges: index}
				if committed {
					tx := mocksqlite.NewMockDeleteStage(t)
					refs := mocksqlite.NewMockBlobRefStore(t)
					db := mocksqlite.NewMockIndexMaintenance(t)
					r.refs, r.db = refs, db
					live := map[string]struct{}{}
					mock.InOrder(
						index.EXPECT().StageDeleteExact(hosts).Return(tx, nil).Once(),
						tx.EXPECT().Commit().Return(nil).Once(),
						trees.EXPECT().Commit().Return(nil).Once(),
						refs.EXPECT().Hashes().Return(live, nil).Once(),
						index.EXPECT().HasLegacy().Return(false, nil).Once(),
						files.EXPECT().CollectBlobs(live).Return(nil).Once(),
					)
					db.EXPECT().BeginReclamation(mock.Anything).Return(nil, errors.New("maintenance unavailable")).Once()
				} else {
					trees.EXPECT().Rollback().Return(nil).Once()
				}
				err := r.recoverHostDeleteStages(func(archiveID, taskID int64) (bool, error) {
					require.True(t, archive)
					require.EqualValues(t, 17, archiveID)
					require.EqualValues(t, 42, taskID)
					return committed, nil
				})
				r.close()
				require.NoError(t, err)
			})
		}
	}
}
