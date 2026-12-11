package server

import (
	"sync"
	"testing"

	sidehandler "github.com/Autumn-27/artex/api/handler/siderequest"
	sidecomponent "github.com/Autumn-27/artex/component/siderequest"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestSideRequestConfigReusesRuntimeAndReleasesBindings(t *testing.T) {
	var cfg *config.Config
	// The fixture's later cleanup closes the owner before this assertion runs.
	t.Cleanup(func() {
		if cfg != nil {
			_, err := sidecomponent.New(cfg)
			require.ErrorContains(t, err, "not initialized")
			require.Nil(t, db.GetDB(), "the fixture closes the shared pool after its users")
		}
	})
	f := newSideHTTPFixture(t)
	var err error
	cfg, err = f.s.httpConfig()
	require.NoError(t, err)
	require.Same(t, f.m.pg, db.GetDB())
	state := f.s.side
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			h, err := sidehandler.New(cfg)
			if err != nil || h == nil {
				t.Errorf("construct handler: %v", err)
			}
			if f.s.Handler() == nil {
				t.Error("construct router")
			}
		})
	}
	wg.Wait()
	require.Same(t, state, f.s.side)
	f.m.mu.RLock()
	registrations := len(f.m.resourceReleases)
	f.m.mu.RUnlock()
	require.Equal(t, 1, registrations)

	parent, path := f.conversation(t)
	f.checkpoint(t, parent)
	e := decodeSide(t, f.call(t, "POST", path, map[string]string{"question": "shared runtime", "client_request_id": "config-construction"}, 202))
	requests, err := sidecomponent.New(cfg)
	require.NoError(t, err)
	require.NoError(t, requests.Cancel(t.Context(), e.ID))
	waitSide(t, f.m.pg, e.ID, "cancelled")
}
