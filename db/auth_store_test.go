package db_test

import (
	"fmt"
	"sync"
	"testing"

	"github.com/Autumn-27/artex/common/tests"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestAuthStorePostgres(t *testing.T) {
	pg := tests.InitTestDB(t)
	store := db.NewAuthStoreWithDB(pg)
	ctx := t.Context()
	hash, ok, err := store.PasswordHash(ctx)
	require.NoError(t, err)
	require.False(t, ok)
	require.Empty(t, hash)
	// Concurrent initializers must produce exactly one winner without overwrites.
	type result struct {
		hash     string
		inserted bool
		err      error
	}
	results := make(chan result, 8)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			value := fmt.Sprintf("hash-%d", i)
			inserted, err := store.InitializePassword(ctx, value)
			results <- result{value, inserted, err}
		})
	}
	wg.Wait()
	close(results)
	winners := 0
	winner := ""
	for r := range results {
		require.NoError(t, r.err)
		if r.inserted {
			winners++
			winner = r.hash
		}
	}
	require.Equal(t, 1, winners)
	hash, ok, err = store.PasswordHash(ctx)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, winner, hash)
	settings := db.NewSettingsStoreWithDB(pg)
	saved, ok, err := settings.GetSetting("auth.password_hash")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, winner, saved)
	// An existing empty row is still protected by the primary key.
	require.NoError(t, settings.SetSetting("auth.password_hash", ""))
	inserted, err := store.InitializePassword(ctx, "must-not-overwrite")
	require.NoError(t, err)
	require.False(t, inserted)
	hash, ok, err = store.PasswordHash(ctx)
	require.NoError(t, err)
	require.True(t, ok)
	require.Empty(t, hash)
	require.NoError(t, store.SetPasswordHash(ctx, "changed"))
	saved, ok, err = settings.GetSetting("auth.password_hash")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "changed", saved)
	require.NoError(t, pg.Close())
	_, _, err = store.PasswordHash(ctx)
	require.Error(t, err)
	_, err = store.InitializePassword(ctx, "closed")
	require.Error(t, err)
	require.Error(t, store.SetPasswordHash(ctx, "closed"))
}
