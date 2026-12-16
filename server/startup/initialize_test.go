package startup

import (
	"context"
	"path/filepath"
	"testing"
	"testing/synctest"

	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestInitializeRequiresInitializedDatabase(t *testing.T) {
	require.Nil(t, db.GetDB())
	var app Resources
	defer app.shutdownForTest()
	dir := filepath.Join(t.TempDir(), "data")
	s, err := app.Initialize(t.Context(), &config.Config{DataDir: dir, SkillDir: t.TempDir()})
	require.ErrorIs(t, err, db.ErrDBUninitialized)
	require.Nil(t, s)
	require.Nil(t, db.GetDB())
	require.NoDirExists(t, dir)
	require.Nil(t, app.resources)
}

func TestFinishReleasesStartupOnlyAfterBothCancellationAndReturn(t *testing.T) {
	for _, cancelFirst := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			var life Resources
			ctx, finish, ok := life.userGroup().Begin(t.Context())
			require.True(t, ok)
			setup := &Setup{ctx: ctx, finish: finish}
			first, second := setup.Finish, func() { life.Cancel(context.Canceled) }
			if cancelFirst {
				first, second = second, first
			}
			first()
			done := make(chan struct{})
			go func() {
				life.Close()
				close(done)
			}()
			synctest.Wait()
			select {
			case <-done:
				t.Fatal("released resources before startup returned and cancellation arrived")
			default:
			}
			second()
			<-done
		})
	}
}
