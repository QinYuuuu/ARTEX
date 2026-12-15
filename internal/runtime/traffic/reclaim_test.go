package traffic

import (
	"context"
	"testing"

	mocksqlite "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/store/database/sqlite"
	mockfiles "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/store/file/traffic"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestCloseInterruptsReclamationAndWaitsForFiles(t *testing.T) {
	db := mocksqlite.NewMockIndexMaintenance(t)
	pass := mocksqlite.NewMockReclamation(t)
	files := mockfiles.NewMockDeleteStage(t)
	r := &recorder{db: db, closed: make(chan struct{})}
	entered := make(chan struct{})
	allowCleanup := make(chan struct{})
	cleaned := make(chan struct{})
	files.EXPECT().Commit().Run(func() { <-allowCleanup; close(cleaned) }).Return(nil).Once()
	db.EXPECT().BeginReclamation(mock.Anything).Return(pass, nil).Once()
	pass.EXPECT().Step(mock.Anything).Run(func(context.Context) { close(entered); <-r.closed }).Return(true, nil).Once()
	pass.EXPECT().Close().Return(nil).Once()
	r.reapStage(files)
	r.reclaim()
	<-entered
	r.reclaim() // one pass at a time
	done := make(chan struct{})
	go func() { r.close(); close(done) }()
	<-r.closed
	select {
	case <-done:
		t.Fatal("closed before staged files were removed")
	default:
	}
	close(allowCleanup)
	<-done
	<-cleaned
	require.False(t, r.reclaiming.Load())
	r.close()
}
