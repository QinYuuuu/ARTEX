package main

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/api/httpbase"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/selfupdate"
)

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

func TestRunHTTPStopAndRestartPreserveCauseAndExitCode(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(map[bool]string{false: "signal", true: "restart"}[restart], func(t *testing.T) {
			signalCtx, stop := context.WithCancel(context.Background())
			defer stop()
			appCtx, shutdown := context.WithCancelCause(context.Background())
			defer shutdown(nil)
			restarts := make(chan struct{}, 1)
			want := 0
			if restart {
				restarts <- struct{}{}
				want = selfupdate.ExitRestart
			} else {
				stop()
			}
			srv := httpbase.NewGracefulServer(httpbase.GraceServerOpt{Addr: "127.0.0.1:0"}, http.NotFoundHandler())
			srv.RegisterOnShutdown(func() { shutdown(agent.AbortShutdown) })
			if got := runHTTP(signalCtx, restarts, srv); got != want {
				t.Fatalf("exit code = %d, want %d", got, want)
			}
			if code, _, _, ok := agent.AbortReason(appCtx); !ok || code != "shutdown" {
				t.Fatalf("code=%q ok=%v, want shutdown", code, ok)
			}
		})
	}
}

func TestRunHTTPReturnsFailureForOccupiedAddress(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	srv := httpbase.NewGracefulServer(httpbase.GraceServerOpt{Addr: listener.Addr().String()}, http.NotFoundHandler())
	if code := runHTTP(t.Context(), nil, srv); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
}
