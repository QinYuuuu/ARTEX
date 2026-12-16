package startup

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/Autumn-27/artex/builder/trafficproxy"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	interceptruntime "github.com/Autumn-27/artex/internal/runtime/intercept"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	trafficruntime "github.com/Autumn-27/artex/internal/runtime/traffic"
	"github.com/google/uuid"
)

// Setup borrows the application's process resources. Each runtime module
// owns its mutable state and publishes it under the same application ID.
type Setup struct {
	scheduler     taskruntime.Scheduler
	ctx           context.Context
	finish        func()
	proxy         trafficruntime.AgentProxy
	reviews       *llmruntime.ReviewModels
	agents        *llmruntime.Execution
	life          *Resources
	pg            *db.DB
	taskStore     db.TaskStore
	settingsStore db.SettingsStore
	nodeStore     db.ExplorationNodeStore
	edgeStore     db.ExplorationEdgeStore
	registry      taskruntime.Registry
	models        *llmruntime.Runtime
	dir           string
	runtimeConfig *config.Config
}

func (s *Setup) Listener() trafficproxy.Proxy { return s.proxy.Listener }

// RuntimeConfig returns a detached snapshot without database credentials.
func (s *Setup) RuntimeConfig() config.Config {
	return *s.runtimeConfig
}

func componentConfig(cfg *config.Config) *config.Config {
	return &config.Config{
		RuntimeID:               uuid.NewString(),
		SkillDir:                cfg.SkillDir,
		FilePath:                cfg.FilePath,
		SideRequestOutputTokens: cfg.SideRequestOutputTokens,
	}
}

// Claim the lifetime and install cleanup atomically with respect to Shutdown.
// Failed attempts release their registrations and may retry.
func (r *Setup) initRuntimeResources(cfg *config.Config) (err error) {
	life := r.life
	life.mu.Lock()
	defer life.mu.Unlock()
	if life.closed || life.resources != nil {
		return errors.New("application lifetime is closed or already in use")
	}

	// Worker processes may change directories. Keep the recorder's CA path absolute.
	dir := cfg.DataDir
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	r.models.Initialize()
	r.reviews = &llmruntime.ReviewModels{}
	app := componentConfig(cfg)
	app.DataDir = dir
	var releases runtimeReleases
	defer func() {
		if err != nil {
			releases.release()
		}
	}()
	if err := releases.add(interceptruntime.Register(app)); err != nil {
		return err
	}
	if err := releases.add(llmruntime.BindReviewModels(app, r.reviews)); err != nil {
		return err
	}
	proxy, release, err := trafficruntime.Register(app, dir, cfg.ProxyAddr, r.taskStore)
	if err != nil {
		return err
	}
	releases = append(releases, release)
	r.proxy = proxy
	r.dir, r.runtimeConfig = dir, app
	life.resources = releases
	life.closeModels = r.models.Close
	return nil
}
