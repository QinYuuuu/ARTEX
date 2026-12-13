package task

import (
	"context"
	"testing"

	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func TestArchiveUsesExecutionBindingAndApplicationContext(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	r := &Registry{}
	release, err := Bind(cfg, r, nil)
	require.NoError(t, err)
	t.Cleanup(release)
	_, _, err = LookupArchiveWorker(cfg)
	require.ErrorIs(t, err, errExecutionUnavailable)
	release()

	app, cancel := context.WithCancel(t.Context())
	defer cancel()
	var events []string
	step := func(name string) func(string) {
		return func(id string) {
			require.Equal(t, "7", id)
			require.True(t, r.Exists(id))
			events = append(events, name)
		}
	}
	r.Write(func(w Writer) { w.Put(fixtureHandle("7")); w.SetActive("7") })
	exec := Execution{
		Context: app,
		Runner: lifecycleRunner{stop: step("stop"), restore: func(ctx context.Context, n int64) {
			require.Same(t, app, ctx)
			require.EqualValues(t, 7, n)
			events = append(events, "restore")
		}},
		BeginDelete: func(id string) bool { step("barrier")(id); return true },
		AbortDelete: step("abort"),
		Drain: Drain{CancelChat: step("cancel"), WaitIdle: func(ctx context.Context, id string) error {
			_, ok := ctx.Deadline()
			require.True(t, ok)
			step("idle")(id)
			return nil
		}, SideQuestions: func(_ context.Context, id string) error { step("side")(id); return nil }},
		EvictAgents: step("evict"),
	}
	release, err = bind(cfg, r, nil, &exec)
	require.NoError(t, err)
	t.Cleanup(release)
	worker, signal, err := LookupArchiveWorker(cfg)
	require.NoError(t, err)
	_, other, err := LookupArchives(cfg)
	require.NoError(t, err)
	require.Same(t, signal, other)
	require.True(t, worker.BeginArchive("7"))
	worker.AbortArchive("7")
	require.True(t, worker.BeginArchive("7"))
	require.NoError(t, worker.DrainArchive(t.Context(), "7"))
	worker.ForgetArchived("7", 7)
	require.False(t, r.Exists("7"))
	require.Empty(t, r.ActiveID())
	worker.LoadRestoredTask(7)
	require.Equal(t, []string{"barrier", "abort", "barrier", "cancel", "idle", "side", "stop", "evict", "restore"}, events)
	release()
	_, _, err = LookupArchiveWorker(cfg)
	require.ErrorContains(t, err, "not initialized")
}
