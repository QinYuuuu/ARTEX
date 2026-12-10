package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestTaskArchiveRestoreHandlerWithMock(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		status int
	}{
		{"accepted", nil, http.StatusAccepted},
		{"state conflict", db.ErrTaskArchiveState, http.StatusConflict},
		{"not found", db.ErrTaskArchiveNotFound, http.StatusNotFound},
		{"storage failure", errors.New("storage unavailable"), http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			archives := mockdb.NewMockTaskArchiveStore(t)
			var queued *db.TaskArchive
			if tc.err == nil {
				queued = &db.TaskArchive{ID: 11, State: db.RestoreQueued}
			}
			archives.EXPECT().QueueTaskArchiveRestore(int64(11)).Return(queued, tc.err).Once()
			s := &Server{m: &Manager{taskArchives: archives}, archiveWake: make(chan struct{}, 1)}
			req := httptest.NewRequest(http.MethodPost, "/api/task-archives/11/restore", nil)
			req.SetPathValue("id", "11")
			response := httptest.NewRecorder()
			s.queueTaskArchiveRestore(response, req)
			require.Equal(t, tc.status, response.Code, response.Body.String())
			if tc.err == nil {
				require.Len(t, s.archiveWake, 1, "accepted work must wake the worker")
				require.Contains(t, response.Body.String(), `"state":"restore_queued"`)
			} else {
				require.Empty(t, s.archiveWake, "rejected work must not wake the worker")
			}
		})
	}
}

func TestTaskArchiveWorkerClaimWithMock(t *testing.T) {
	for _, claimErr := range []error{nil, errors.New("claim failed")} {
		name := "empty queue"
		if claimErr != nil {
			name = "claim error"
		}
		t.Run(name, func(t *testing.T) {
			archives := mockdb.NewMockTaskArchiveStore(t)
			archives.EXPECT().ClaimTaskArchiveJob(t.Context()).Return(nil, claimErr).Once()
			s := &Server{ctx: t.Context(), m: &Manager{taskArchives: archives}}
			require.ErrorIs(t, s.runOneTaskArchiveJob(), claimErr)
		})
	}
}

func TestTaskArchiveRestoreRecoveryWithMocks(t *testing.T) {
	for _, lookupFails := range []bool{false, true} {
		name := "completed restore retains installed files"
		if lookupFails {
			name = "lookup failure retains recovery journal"
		}
		t.Run(name, func(t *testing.T) {
			dataDir := t.TempDir()
			extracted := filepath.Join(taskArchiveRoot(dataDir), ".restore", "11-test")
			source := filepath.Join(extracted, "files", "tasks", "42", "evidence.txt")
			require.NoError(t, os.MkdirAll(filepath.Dir(source), 0o700))
			require.NoError(t, os.WriteFile(source, []byte("evidence"), 0o600))
			_, err := installTaskArchiveFiles(dataDir, extracted, "42", 11)
			require.NoError(t, err)

			archives := mockdb.NewMockTaskArchiveStore(t)
			tasks := mockdb.NewMockTaskStore(t)
			archives.EXPECT().IsTaskArchiveRestored(int64(11)).Return(false, db.ErrTaskArchiveNotFound).Once()
			var lookupErr error
			if lookupFails {
				lookupErr = errors.New("task lookup failed")
				tasks.EXPECT().GetTask(int64(42)).Return(nil, lookupErr).Once()
			} else {
				tasks.EXPECT().GetTask(int64(42)).Return(&db.Task{ID: 42}, nil).Once()
			}
			require.ErrorIs(t, recoverTaskArchiveRestoreStages(dataDir, archives, tasks), lookupErr)
			content, err := os.ReadFile(filepath.Join(dataDir, "tasks", "42", "evidence.txt"))
			require.NoError(t, err)
			require.Equal(t, "evidence", string(content))
			journal := filepath.Join(extracted, "restore-journal.json")
			if lookupFails {
				require.FileExists(t, journal)
			} else {
				require.NoDirExists(t, extracted)
			}
		})
	}
}
