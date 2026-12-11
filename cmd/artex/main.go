// Command artex runs the ARTEX backend: the dual SQLite graph stores,
// the event-driven exploration engine, and the JSON HTTP API consumed by the
// shadcn/ui frontend.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/api/httpbase"
	jwtbuilder "github.com/Autumn-27/artex/builder/jwt"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/logruntime"
	"github.com/Autumn-27/artex/internal/updateruntime"
	"github.com/Autumn-27/artex/selfupdate"
	"github.com/Autumn-27/artex/server"
	"github.com/Autumn-27/artex/server/cron"
	"github.com/Autumn-27/artex/server/startup"
)

// version is the build version, injected at release time via
// -ldflags "-X main.version=<tag>". Defaults to "dev" for local builds.
var version = "dev"

const banner = `
    _    ____ _____ _______  __
   / \  |  _ \_   _| ____\ \/ /
  / _ \ | |_) || | |  _|  \  /
 / ___ \|  _ < | | | |___ /  \
/_/   \_\_| \_\|_| |_____/_/\_\
`

// printBanner writes the startup banner + version/runtime info to stdout.
func printBanner(addr string) {
	fmt.Print(banner)
	fmt.Println("  AI 自主渗透测试系统")
	fmt.Printf("  版本 %s  ·  %s/%s  ·  %s  ·  监听 %s\n\n",
		version, runtime.GOOS, runtime.GOARCH, runtime.Version(), addr)
}

// main only maps run's result onto the process exit code. The exit code is part
// of the update protocol — the supervising start script reads it to decide
// whether to relaunch us (see selfupdate.ExitRestart) — so the body has to live
// in a function that can *return* rather than os.Exit past its own defers.
func main() {
	os.Exit(run())
}

func run() int {
	var (
		addr    = flag.String("addr", ":8787", "HTTP listen address")
		dataDir = flag.String("data", filepath.Join(config.BaseDir(), "data"), "data directory for SQLite stores (default: data/ next to the executable)")
		proxy   = flag.String("proxy", "127.0.0.1:8788", "traffic recording proxy address (empty to disable)")
	)
	flag.Parse()

	// hand the build version to the server package so GET /api/health can report it
	// to the frontend top bar.
	server.BuildVersion = version

	printBanner(*addr)

	// capture backend logs into the in-memory sink (still to stderr) so the /logs
	// page can show a live log stream. Do this first, to catch startup logs too.
	logruntime.StartCapture()

	// Self-update bootstrap: swap in a staged binary, or count a post-swap boot
	// attempt and roll back if the new build keeps dying. Must run before we open
	// the stores or bind a port — this may end with "exit and let the start script
	// relaunch me", and there is no point paying for either first.
	action, upState := selfupdate.Bootstrap()
	if action == selfupdate.Restart {
		return selfupdate.ExitRestart
	}

	// surface which config file the binary reads (absolute, so `go run`'s relative
	// "config.json" — resolved against the CWD — is unambiguous).
	cfgPath := config.Path()
	if abs, e := filepath.Abs(cfgPath); e == nil {
		cfgPath = abs
	}
	if _, e := os.Stat(cfgPath); e == nil {
		log.Printf("[config] 配置文件: %s", cfgPath)
	} else {
		log.Printf("[config] 配置文件: %s (不存在 — 将仅尝试环境变量 ARTEX_PG_DSN)", cfgPath)
	}

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, shutdown := context.WithCancelCause(context.Background())
	defer shutdown(agent.AbortShutdown)

	if err := db.InitDB(); err != nil {
		slog.Error("initialize database", "error", err)
		return 1
	}
	defer func() {
		if err := db.CloseDB(); err != nil {
			slog.Error("close database", "error", err)
		}
	}()
	if err := db.MigrateDB(sigCtx); err != nil {
		slog.Error("migrate database", "error", err)
		return 1
	}
	if err := startup.RecoverInterruptedRetests(sigCtx); err != nil {
		slog.Error("recover exploration", "error", err)
		return 1
	}

	mgr, err := server.NewManager(*dataDir, *proxy)
	if err != nil {
		slog.Error("initialize manager", "error", err)
		return 1
	}
	defer func() {
		shutdown(agent.AbortShutdown)
		if err := mgr.Close(); err != nil {
			slog.Error("close manager", "error", err)
		}
	}()

	// Maintenance stops after HTTP shutdown and before shared stores close.
	stopMaintenance := cron.StartMaintenance(context.Background(), dto.UpdateBootState{
		Detail: upState.Detail, RolledBack: upState.RolledBack,
	})
	defer stopMaintenance()

	skillDir := config.SkillDir()
	if abs, err := filepath.Abs(skillDir); err == nil {
		skillDir = abs
	}
	log.Printf("[config] skill 目录: %s", skillDir)
	key, err := jwtbuilder.LoadOrCreateKey(config.BaseDir(), *dataDir)
	if err != nil {
		slog.Error("load JWT key", "error", err)
		return 1
	}
	srv, err := server.New(ctx, mgr, skillDir, key)
	if err != nil {
		slog.Error("initialize server", "error", err)
		return 1
	}
	httpSrv := httpbase.NewGracefulServer(httpbase.GraceServerOpt{
		Addr:              *addr,
		ReadHeaderTimeout: 10 * time.Second,
		ShutdownTimeout:   5 * time.Second,
	}, srv.Handler())
	httpSrv.RegisterOnShutdown(func() { shutdown(agent.AbortShutdown) })
	log.Printf("ARTEX %s backend starting on %s (data=%s, workers=%d)", version, *addr, *dataDir, mgr.Workers())
	return runHTTP(sigCtx, updateruntime.RestartRequested(), httpSrv)
}

// runHTTP maps application stop requests onto the HTTP lifetime while preserving
// the supervisor's normal-stop, failure and update-restart exit codes.
func runHTTP(signalCtx context.Context, restart <-chan struct{}, srv *httpbase.GracefulServer) int {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	served := make(chan error, 1)
	go func() { served <- srv.Run(ctx) }()

	code := 0
	serveReturned := false
	select {
	case <-signalCtx.Done():
	case <-restart:
		code = selfupdate.ExitRestart
	case err := <-served:
		serveReturned = true
		if err != nil {
			slog.Error("serve HTTP", "error", err)
			code = 1
		}
	}

	cancel()
	if !serveReturned {
		if err := <-served; err != nil {
			slog.Error("stop HTTP", "error", err)
			if code == 0 {
				code = 1
			}
		}
	}
	return code
}
