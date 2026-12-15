// Command artex starts the ARTEX backend.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"runtime"
	"syscall"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/api/httpbase"
	"github.com/Autumn-27/artex/api/router"
	jwtbuilder "github.com/Autumn-27/artex/builder/jwt"
	"github.com/Autumn-27/artex/builder/store/database/sqlite"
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

// Release builds set this with -ldflags "-X main.version=<tag>".
var version = "dev"

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	flags := flag.NewFlagSet(os.Args[0], flag.ContinueOnError)
	overrides, err := parseOptions(flags, args)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		return 2
	}

	// A staged update can request a restart before configuration, database
	// initialization or socket binding. The supervisor consumes the exit code.
	logruntime.StartCapture()
	action, state := selfupdate.Bootstrap()
	if action == selfupdate.Restart {
		return selfupdate.ExitRestart
	}
	cfg, err := config.LoadConfig(overrides)
	if err != nil {
		slog.Error("load configuration", "error", err)
		return 1
	}
	printStartup(&cfg)

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runApplication(sigCtx, &cfg, dto.UpdateBootState{
		Detail: state.Detail, RolledBack: state.RolledBack,
	})
}

// Only visited flags override configuration. In particular, -proxy= disables
// the recorder while an omitted flag keeps the configured default.
func parseOptions(flags *flag.FlagSet, args []string) (config.Options, error) {
	var (
		addr    = flags.String("addr", "", "HTTP listen address (default :8787)")
		dataDir = flags.String("data", "", "data directory for SQLite stores (default: data/ next to the executable)")
		proxy   = flags.String("proxy", "", "traffic recording proxy address (default 127.0.0.1:8788; empty to disable)")
	)
	if err := flags.Parse(args); err != nil {
		return config.Options{}, err
	}

	var overrides config.Options
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "data":
			overrides.DataDir = dataDir
		case "addr":
			overrides.ListenAddr = addr
		case "proxy":
			overrides.ProxyAddr = proxy
		}
	})
	return overrides, nil
}

const banner = `
    _    ____ _____ _______  __
   / \  |  _ \_   _| ____\ \/ /
  / _ \ | |_) || | |  _|  \  /
 / ___ \|  _ < | | | |___ /  \
/_/   \_\_| \_\|_| |_____/_/\_\
`

func printStartup(cfg *config.Config) {
	fmt.Print(banner)
	fmt.Println("  AI 自主渗透测试系统")
	fmt.Printf("  版本 %s  ·  %s/%s  ·  %s  ·  监听 %s\n\n",
		version, runtime.GOOS, runtime.GOARCH, runtime.Version(), cfg.ListenAddr)
	if _, err := os.Stat(cfg.FilePath); err == nil {
		log.Printf("[config] 配置文件: %s", cfg.FilePath)
	} else {
		log.Printf("[config] 配置文件: %s (不存在 — 使用环境配置)", cfg.FilePath)
	}
}

// The database outlives every service, including on partial startup failure.
func runApplication(sigCtx context.Context, cfg *config.Config, boot dto.UpdateBootState) int {
	if err := db.InitDB(cfg); err != nil {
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

	// Recording is optional. Keep SQLite alive until the recorder and all
	// background reclamation have drained, then close it before PostgreSQL.
	if cfg.ProxyAddr != "" {
		if err := sqlite.InitDB(cfg.SQLite); err != nil {
			slog.Warn("disable traffic recording", "error", err)
		} else {
			defer func() {
				if err := sqlite.CloseDB(); err != nil {
					slog.Error("close SQLite index", "error", err)
				}
			}()
		}
	}
	return runServices(sigCtx, cfg, boot)
}

func runServices(sigCtx context.Context, cfg *config.Config, boot dto.UpdateBootState) int {
	var life server.Lifetime
	defer life.Shutdown(agent.AbortShutdown)

	ctx, stopApp := applicationContext()
	defer stopApp() // Covers startup and listen errors before the HTTP shutdown hook.

	// Maintenance has its own lifetime and must survive HTTP draining.
	stopMaintenance := cron.StartMaintenance(context.Background(), boot)
	defer stopMaintenance()

	_ = os.MkdirAll(cfg.SkillDir, 0o755)
	log.Printf("[config] skill 目录: %s", cfg.SkillDir)
	key, err := loadJWTKey(cfg)
	if err != nil {
		slog.Error("load JWT key", "error", err)
		return 1
	}
	srv, err := server.New(ctx, &life, cfg)
	if err != nil {
		slog.Error("initialize server", "error", err)
		return 1
	}
	httpSrv, err := newHTTPServer(srv.RuntimeConfig(), cfg.ListenAddr, cfg.DataDir, key)
	if err != nil {
		slog.Error("initialize router", "error", err)
		return 1
	}
	httpSrv.RegisterOnShutdown(stopApp)
	log.Printf("ARTEX %s backend starting on %s (data=%s, workers=%d)", version, cfg.ListenAddr, cfg.DataDir, srv.WorkerCount())
	return runHTTP(sigCtx, updateruntime.RestartRequested(), httpSrv.Run)
}

// Signals stop HTTP admission first. Cancelling the application directly on
// a signal would interrupt handlers before the listener has closed.
func applicationContext() (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(context.Background())
	return ctx, func() { cancel(agent.AbortShutdown) }
}

func loadJWTKey(cfg *config.Config) ([]byte, error) {
	key, err := jwtbuilder.LoadOrCreateKey(cfg.BaseDir, cfg.DataDir)
	if err != nil {
		return nil, err
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("JWT signing key must contain 32 bytes")
	}
	return key, nil
}

// The router receives the published runtime snapshot without startup credentials.
func newHTTPServer(runtimeConfig config.Config, addr, dataDir string, key []byte) (*httpbase.GracefulServer, error) {
	handler, err := router.New(&runtimeConfig, dataDir, version, key)
	if err != nil {
		return nil, err
	}
	return httpbase.NewGracefulServer(httpbase.GraceServerOpt{Addr: addr}, handler), nil
}

// runHTTP always joins the HTTP server before the caller releases resources.
// A requested update must still restart if draining reports an error.
func runHTTP(signalCtx context.Context, restart <-chan struct{}, serve func(context.Context) error) int {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	served := make(chan error, 1)
	go func() { served <- serve(ctx) }()

	code := 0
	select {
	case <-signalCtx.Done():
	case <-restart:
		code = selfupdate.ExitRestart
	case err := <-served:
		if err != nil {
			slog.Error("serve HTTP", "error", err)
			return 1
		}
		return 0
	}

	cancel()
	if err := <-served; err != nil {
		slog.Error("stop HTTP", "error", err)
		if code == 0 {
			return 1
		}
	}
	return code
}
