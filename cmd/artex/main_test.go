package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/selfupdate"
	"github.com/stretchr/testify/require"
)

func TestParseOptionsPreservesExplicitOverrides(t *testing.T) {
	parse := func(args ...string) config.Options {
		t.Helper()
		flags := flag.NewFlagSet("artex", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		options, err := parseOptions(flags, args)
		require.NoError(t, err)
		return options
	}

	require.Equal(t, config.Options{}, parse())
	opts := parse("-proxy=")
	require.NotNil(t, opts.ProxyAddr)
	require.Empty(t, *opts.ProxyAddr)
	require.Nil(t, opts.DataDir)
	require.Nil(t, opts.ListenAddr)

	opts = parse("-data", "work", "-addr=:8123", "-proxy=", "-proxy", "localhost:8080")
	require.Equal(t, "work", *opts.DataDir)
	require.Equal(t, ":8123", *opts.ListenAddr)
	require.Equal(t, "localhost:8080", *opts.ProxyAddr)
	require.Equal(t, config.Options{}, parse(), "parsing again must not retain prior overrides")
}

func TestCommandLineExitCodes(t *testing.T) {
	require.Equal(t, 0, run([]string{"-h"}))
	require.Equal(t, 2, run([]string{"-unknown"}))
	require.Equal(t, 2, run([]string{"-data"}))
}

func TestLoadJWTKeyChecksStartupKeyLength(t *testing.T) {
	cfg := &config.Config{BaseDir: t.TempDir(), DataDir: t.TempDir()}
	key, err := loadJWTKey(cfg)
	if err != nil || len(key) != 32 {
		t.Fatalf("generated key length = %d, error = %v", len(key), err)
	}
	// The storage layer preserves longer legacy keys. Startup still requires 32 bytes.
	if err := os.WriteFile(filepath.Join(cfg.BaseDir, "jwt.key"), append(key, 'x'), 0600); err != nil {
		t.Fatal(err)
	}
	if key, err := loadJWTKey(cfg); err == nil || key != nil {
		t.Fatal("accepted an oversized signing key")
	}
}

func TestRunHTTPWaitsForDrainAndPreservesExitCode(t *testing.T) {
	failure := errors.New("drain failed")
	for _, tc := range []struct {
		name     string
		restart  bool
		drainErr error
		want     int
	}{
		{"signal", false, nil, 0},
		{"signal with drain error", false, failure, 1},
		{"restart", true, nil, selfupdate.ExitRestart},
		{"restart with drain error", true, failure, selfupdate.ExitRestart},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				signalCtx, signal := context.WithCancel(t.Context())
				defer signal()
				appCtx, stopApp := applicationContext()
				defer stopApp()
				restart := make(chan struct{})
				drained := make(chan struct{})
				result := make(chan int, 1)
				serve := func(ctx context.Context) error {
					<-ctx.Done()
					stopApp() // The HTTP shutdown hook runs before draining.
					<-drained
					return tc.drainErr
				}
				go func() { result <- runHTTP(signalCtx, restart, serve) }()
				synctest.Wait()
				require.NoError(t, appCtx.Err())
				if tc.restart {
					close(restart)
				} else {
					signal()
				}
				synctest.Wait()
				require.ErrorIs(t, context.Cause(appCtx), agent.AbortShutdown)
				require.Empty(t, result, "application cleanup must wait for HTTP draining")
				close(drained)
				require.Equal(t, tc.want, <-result)
			})
		})
	}
}

func TestRunHTTPHandlesEarlyServerReturn(t *testing.T) {
	require.Equal(t, 1, runHTTP(t.Context(), nil, func(context.Context) error {
		return errors.New("listen failed")
	}))
	require.Zero(t, runHTTP(t.Context(), nil, func(context.Context) error { return nil }))
}
