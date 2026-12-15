package trafficruntime

import (
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestDeletionCommittedRequiresConfirmedAbsence(t *testing.T) {
	failure := errors.New("read failed")
	tasks := mockdb.NewMockTaskStore(t)
	tasks.EXPECT().GetTask(int64(1)).Return(&db.Task{}, nil).Once()
	tasks.EXPECT().GetTask(int64(2)).Return(nil, nil).Once()
	tasks.EXPECT().GetTask(int64(3)).Return(nil, failure).Once()
	for _, tc := range []struct {
		id   int64
		want bool
		err  error
	}{{1, false, nil}, {2, true, nil}, {3, false, failure}} {
		committed, err := deletionCommitted(tasks, tc.id)
		require.ErrorIs(t, err, tc.err)
		require.Equal(t, tc.want, committed)
	}
	committed, err := deletionCommitted(tasks, 0)
	require.ErrorContains(t, err, "任务 ID")
	require.False(t, committed)
	committed, err = deletionCommitted(nil, 1)
	require.NoError(t, err)
	require.False(t, committed)
}

func TestDisabledRecordingKeepsLiveProxySettings(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	proxy, release, err := Register(cfg, t.TempDir(), "", nil)
	require.NoError(t, err)
	t.Cleanup(release)
	_, _, err = Register(cfg, t.TempDir(), "", nil)
	require.ErrorContains(t, err, "already registered")
	borrowed, err := Lookup(cfg)
	require.NoError(t, err)
	require.Same(t, proxy.Settings, borrowed.Settings)
	require.Nil(t, proxy.Recorder)
	proxy.Settings.PublishGlobalProxy("http://localhost:8080")
	addr, cert := borrowed.Snapshot()
	require.Equal(t, "http://localhost:8080", addr)
	require.Empty(t, cert)
	release()
	_, err = Lookup(cfg)
	require.Error(t, err)
}
