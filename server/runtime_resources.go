package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/Autumn-27/artex/agent"
	settingscomponent "github.com/Autumn-27/artex/component/settings"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/enrich"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	"github.com/Autumn-27/artex/internal/trafficruntime"
	"github.com/Autumn-27/artex/server/startup"
	"github.com/Autumn-27/artex/traffic"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/google/uuid"
)

// initRuntimeResources publishes process-wide resources before any component
// binding observes them. The application lifetime owns their release.
func (s *Runtime) initRuntimeResources(cfg *config.Config) error {
	life := s.life
	// Claim the lifetime and register both cleanup callbacks atomically with
	// respect to Shutdown and other constructors. Failed attempts can retry.
	life.mu.Lock()
	defer life.mu.Unlock()
	if life.closed || life.releaseResources != nil {
		return errors.New("application lifetime is closed or already in use")
	}

	// Resolve the data dir to an ABSOLUTE path up front. Every data path derives
	// from it — notably the MITM CA cert, whose path is injected into worker shells
	// (SSL_CERT_FILE/CURL_CA_BUNDLE) and read by WebFetch. A relative path (the
	// default is "./data" under `go run`) only resolves when the current working
	// directory happens to match, so curl/WebFetch in a different CWD fail to load
	// the CA → TLS to the proxy breaks (curl 000 / EOF). Absolute makes it CWD-proof.
	dir := cfg.DataDir
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	s.dir = dir

	models := s.modelRuntime()
	if s.registry == nil {
		s.registry = taskruntime.Get()
	}

	var releases runtimeReleases
	resourceConfig := &config.Config{RuntimeID: uuid.NewString()}
	if err := s.bindIntercept(resourceConfig, &releases); err != nil {
		releases.release()
		return err
	}
	s.resourceConfig = resourceConfig

	if cfg.ProxyAddr != "" {
		tr, err := traffic.Open(filepath.Join(dir, "traffic"), cfg.ProxyAddr)
		if err != nil {
			log.Printf("[traffic] disabled: %v", err)
		} else {
			err = tr.RecoverHostDeleteStages(func(_ int64, taskID int64) (bool, error) {
				if taskID <= 0 {
					return false, errors.New("归档流量暂存日志缺少任务 ID")
				}
				if s.taskStore == nil {
					return false, nil
				}
				task, taskErr := s.taskStore.GetTask(taskID)
				if taskErr != nil {
					return false, taskErr
				}
				// Archived/permanently deleted tasks are hidden from GetTask. A
				// restored task is visible and needs the staged traffic put back.
				return task == nil, nil
			})
			if err != nil {
				_ = tr.Close()
				releases.release()
				return fmt.Errorf("recover traffic delete staging: %w", err)
			}
			s.traffic = tr
		}
	}
	// Publish the startup identity only after recovery has selected the recorder.
	if err := releases.add(trafficruntime.Bind(s.resourceConfig, s.agentProxy())); err != nil {
		if s.traffic != nil {
			_ = s.traffic.Close()
		}
		releases.release()
		return err
	}
	if s.traffic != nil {
		life.cron.StartTrafficProxy(context.Background(), cfg.ProxyAddr, s.traffic)
	}
	startup.InitializeSettings(&s.settingsState)
	proxy := s.settingsState.RuntimeSnapshot().GlobalProxy
	if s.traffic != nil {
		if err := s.traffic.SetUpstreamProxy(proxy); err != nil {
			log.Printf("[proxy] 全局代理 %q 无效，已忽略: %v", proxy, err)
		}
	}
	// Asset auto-completion engine (§5): HTTP probes routed through the recording
	// proxy (via ProxyAddr, which honors the traffic-capture toggle).
	s.enrich = enrich.New(s.assets, s.ProxyAddr, 4)
	// Reconcile the seeded browser MCP with the persisted capture state, so a
	// restart with capture already on keeps Playwright routed through the proxy.
	settingscomponent.SyncBrowserProxy(s.resourceConfig)

	life.releaseResources = func() {
		if s.traffic != nil {
			s.traffic.Close()
		}
		releases.release()
	}
	life.closeModels = models.Close
	return nil
}

// buildEngine binds the existing application resources without retaining the
// composition root as the task loader. Keep the query interface nil for
// pool-free tests.
func (s *Runtime) buildEngine() *Engine {
	e := newEngine()
	e.assets = agent.NewAssetStores(s.pg)
	e.enrich = s.enrich
	if s.pg != nil {
		e.explorations = db.NewExplorationStoreWithDB(s.pg)
		e.llmStore = db.NewLLMStoreWithDB(s.pg)
		e.nodes = db.NewExplorationNodeStoreWithDB(s.pg)
		e.activity = db.NewExplorationActivityStoreWithDB(s.pg)
	}
	e.registry = s.taskRegistry()
	e.tasks = s.taskStorage()
	e.users = &s.life.users
	e.resourceConfig = s.resourceConfig
	return e
}

func (s *Runtime) agentProxy() trafficruntime.AgentProxy {
	return trafficruntime.AgentProxy{Settings: &s.settingsState, Recorder: s.traffic}
}

// ProxyAddr reports the recording proxy address honoring the capture toggle.
func (s *Runtime) ProxyAddr() string {
	addr, _ := s.agentProxy().Snapshot()
	return addr
}

// TrafficEnabled reports whether traffic capture is on (default off). When off,
// no proxy/traffic tools/prompt are injected into agents (nothing is recorded).
func (s *Runtime) TrafficEnabled() bool {
	return s.settingsState.RuntimeSnapshot().TrafficCapture
}

// HostTools are runtime host-provided tools added to EVERY agent's base list (via
// ToolAugment); the tools table then filters them per-agent binding. Currently the
// traffic tools, gated by the global capture switch: empty when capture is off, so
// no agent gets traffic_search/traffic_get regardless of binding.
func (s *Runtime) HostTools() []actool.CoreTool {
	if s.traffic == nil || !s.TrafficEnabled() {
		return nil
	}
	return s.traffic.Tools()
}

// modelRuntime returns the process-level model runtime. Construction is lazy so
// a Runtime assembled directly by a test never replaces shared model state.
func (s *Runtime) modelRuntime() *llmruntime.Runtime {
	s.modelsOnce.Do(func() {
		if s.models == nil {
			s.models = &llmruntime.Runtime{}
		}
		s.models.Initialize()
	})
	return s.models
}

// taskRegistry borrows the process registry. A Runtime assembled directly by a
// test keeps its own registry so independent instances never replace shared
// task state.
func (s *Runtime) taskRegistry() *taskruntime.Registry {
	s.registryOnce.Do(func() {
		if s.registry == nil {
			s.registry = &taskruntime.Registry{}
		}
	})
	return s.registry
}
