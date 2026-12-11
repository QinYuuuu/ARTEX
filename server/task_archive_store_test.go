package server

import (
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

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
