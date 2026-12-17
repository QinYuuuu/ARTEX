package taskarchive

import (
	"errors"
	"testing"

	mockfiles "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/file/taskarchive"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestArchiveRecoveryRunsAllStepsAndGatesWorker(t *testing.T) {
	for _, failed := range []string{"", "jobs", "staging", "restore", "deletes"} {
		t.Run("failure_"+failed, func(t *testing.T) {
			store := mockdb.NewMockTaskArchiveStore(t)
			tasks := mockdb.NewMockTaskStore(t)
			files := mockfiles.NewMockStore(t)
			signal := mockruntime.NewMockArchiveSignal(t)
			w := &worker{store: store, tasks: tasks, files: files, signal: signal}
			failures := map[string]error{failed: errors.New("recovery failed")}
			mock.InOrder(
				store.EXPECT().RecoverTaskArchiveJobs().Return(failures["jobs"]).Once(),
				files.EXPECT().RecoverStages(store).Return(failures["staging"]).Once(),
				files.EXPECT().RecoverRestoreStages(store, tasks).Return(failures["restore"]).Once(),
				files.EXPECT().RecoverDeletePackages(store).Return(failures["deletes"]).Once(),
			)
			ready := failed == "" || failed == "jobs"
			if ready {
				signal.EXPECT().NotifyWorker().Once()
			}
			require.Equal(t, ready, w.Recover())
		})
	}
}
