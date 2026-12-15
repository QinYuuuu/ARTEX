// Package settings owns runtime settings validation and ordered persistence.
package settings

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/Autumn-27/artex/builder/trafficproxy"
	"github.com/Autumn-27/artex/builder/websearch"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	llmruntime "github.com/Autumn-27/artex/internal/runtime/llm"
	settingsruntime "github.com/Autumn-27/artex/internal/runtime/settings"
	taskruntime "github.com/Autumn-27/artex/internal/runtime/task"
	trafficruntime "github.com/Autumn-27/artex/internal/runtime/traffic"
)

type service struct {
	Reader
	cfg        *config.Config
	bindingsMu sync.Mutex // protects borrowed runtime references, not settings values
	proxy      proxySource
	mcp        db.MCPStore
	tasks      interface{ Reconcile() }
	models     modelState
	search     websearch.Client
}

type settingsState interface {
	RuntimeSnapshot() dto.SettingsState
	PublishTraffic(bool)
	PublishGlobalProxy(string)
	Snapshot() dto.WebSearchState
	Publish(dto.WebSearchUpdate)
}

type modelState interface {
	InvalidateProfiles()
	Rebuild() error
	RecordingEnabled() bool
	SetRecordingEnabled(bool)
}

// New borrows the initialized database without reading settings or starting work.
// Runtime bindings are resolved on first use so startup reads can use the same
// component before the application has published all of its runtime resources.
func New(cfg *config.Config) component.Settings {
	return &service{cfg: cfg, Reader: Reader{store: db.NewSettingsStore(), profiles: db.NewLLMStore()}, mcp: db.NewMCPStore(), search: websearch.New()}
}

// withRuntime retains successfully borrowed resources across binding release.
// Failed lookups can be retried; each operation uses a copy without sharing the
// binding lock. This never initializes or resets the resources themselves.
func (s *service) withRuntime() (*service, error) {
	s.bindingsMu.Lock()
	defer s.bindingsMu.Unlock()
	bound := &service{cfg: s.cfg, Reader: s.Reader, search: s.search,
		proxy: s.proxy, mcp: s.mcp, tasks: s.tasks, models: s.models}
	var err error
	if bound.state == nil {
		bound.state, err = settingsruntime.Lookup(s.cfg)
		if err != nil {
			return nil, apperrors.New(apperrors.Unavailable, err.Error())
		}
	}
	if bound.models == nil {
		bound.models, err = llmruntime.LookupExecution(s.cfg)
		if err != nil {
			return nil, apperrors.New(apperrors.Unavailable, err.Error())
		}
	}
	if bound.proxy == nil {
		bound.proxy, err = trafficruntime.Lookup(s.cfg)
		if err != nil {
			return nil, apperrors.New(apperrors.Unavailable, err.Error())
		}
	}
	if bound.tasks == nil {
		bound.tasks, _, err = taskruntime.LookupExecution(s.cfg)
		if err != nil {
			return nil, apperrors.New(apperrors.Unavailable, err.Error())
		}
	}
	s.proxy, s.tasks, s.models, s.state = bound.proxy, bound.tasks, bound.models, bound.state
	return bound, nil
}

// Update intentionally retains sequential partial writes; it is not a transaction.
// Cache publication and runtime effects occur only after their preceding writes.
func (s *service) Update(ctx context.Context, req dto.SettingsPatch) (dto.Settings, error) {
	if s.store == nil {
		return dto.Settings{}, apperrors.New(apperrors.Unavailable, "database unavailable")
	}
	bound, err := s.withRuntime()
	if err != nil {
		return dto.Settings{}, err
	}
	s = bound
	if req.ConstraintsInjectPlanner != nil {
		if err := s.store.SetBool(settingConstraintsInjectPlanner, *req.ConstraintsInjectPlanner); err != nil {
			return dto.Settings{}, err
		}
	}
	if req.ConstraintsInjectWorker != nil {
		if err := s.store.SetBool(settingConstraintsInjectWorker, *req.ConstraintsInjectWorker); err != nil {
			return dto.Settings{}, err
		}
	}
	if req.NoaCompaction != nil {
		// 每 run 读的解析器,切换即时对之后启动的 run 生效,无需重建模型。
		if err := s.store.SetBool(settingNoaCompaction, *req.NoaCompaction); err != nil {
			return dto.Settings{}, err
		}
	}
	// 推送全局项:投递引擎每轮重新读取,所以即时生效、无需重启。
	if req.NotifyEnabled != nil {
		if err := s.store.SetBool(settingNotifyEnabled, *req.NotifyEnabled); err != nil {
			return dto.Settings{}, err
		}
	}
	if req.NotifyBaseURL != nil {
		// 统一裁掉尾部斜杠:回链拼接用的是 fmt.Sprintf("%s/function/..."),
		// 留着尾部斜杠会产出 "//function/..." 这种双斜杠路径。
		base := strings.TrimRight(strings.TrimSpace(*req.NotifyBaseURL), "/")
		if base != "" && !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
			return dto.Settings{}, apperrors.New(apperrors.Invalid, "回链地址需以 http:// 或 https:// 开头")
		}
		if err := s.store.SetSetting(settingNotifyPublicBaseURL, base); err != nil {
			return dto.Settings{}, err
		}
	}
	if req.NotifyDigestMins != nil {
		// 下限 1 分钟:更短的周期等于实时推送,那样应该直接把渠道改成 realtime 模式。
		if *req.NotifyDigestMins < 1 || *req.NotifyDigestMins > 24*60 {
			return dto.Settings{}, apperrors.New(apperrors.Invalid, "汇总周期需在 1 到 1440 分钟之间")
		}
		if err := s.store.SetSetting(settingNotifyDigestMinutes, strconv.Itoa(*req.NotifyDigestMins)); err != nil {
			return dto.Settings{}, err
		}
	}
	if req.Workers != nil {
		if err := s.setWorkers(*req.Workers); err != nil {
			return dto.Settings{}, apperrors.New(apperrors.Invalid, err.Error())
		}
	}
	if req.ConcurrencyEnabled != nil || req.ConcurrencyLimit != nil {
		// 部分 PUT:未给的字段用当前值兜底,避免只改一个把另一个重置。
		curOn, curLimit := s.ConcurrencyLimit()
		if curLimit == 0 {
			curLimit = defaultConcurrencyLimit
		}
		on, limit := curOn, curLimit
		if req.ConcurrencyEnabled != nil {
			on = *req.ConcurrencyEnabled
		}
		if req.ConcurrencyLimit != nil {
			limit = *req.ConcurrencyLimit
		}
		if err := s.setConcurrency(on, limit); err != nil {
			return dto.Settings{}, apperrors.New(apperrors.Invalid, err.Error())
		}
		// 立即协调一次:关闭时放行全部排队,调高上限时补位启动,不必等下一个 tick。
		s.tasks.Reconcile()
	}
	if req.PythonInterp != nil {
		if err := s.store.SetSetting(settingPythonInterp, strings.TrimSpace(*req.PythonInterp)); err != nil {
			return dto.Settings{}, err
		}
	}
	if req.LLMRecord != nil {
		// 录制器每次调用读取该标志，切换即时生效，无需重建模型。
		if err := s.setLLMRecordEnabled(*req.LLMRecord); err != nil {
			return dto.Settings{}, err
		}
	}
	changed := false
	if req.LLMPoolEnabled != nil {
		if err := s.store.SetBool(settingLLMPoolOn, *req.LLMPoolEnabled); err != nil {
			return dto.Settings{}, err
		}
		changed = true // the provider chain itself changes shape → rebuild
	}
	if req.LLMPoolBindFallback != nil {
		if err := s.store.SetBool(settingLLMPoolBindFallback, *req.LLMPoolBindFallback); err != nil {
			return dto.Settings{}, err
		}
		changed = true
	}
	if req.LLMPoolEnabled != nil || req.LLMPoolBindFallback != nil {
		// Pinned tasks' planner/worker and per-profile chat agents hold providers
		// built under the OLD switch state — drop them so they pick up the new one.
		s.models.InvalidateProfiles()
	}
	if req.AgentTrafficBinding != nil {
		if err := s.store.SetBool(settingAgentTrafficBinding, *req.AgentTrafficBinding); err != nil {
			return dto.Settings{}, err
		}
	}
	if req.TrafficCapture != nil {
		if err := s.setTrafficEnabled(*req.TrafficCapture); err != nil {
			return dto.Settings{}, err
		}
		changed = true
	}
	if req.GlobalProxy != nil {
		// Validation failure (bad scheme/host) is a client error, not a 500.
		if err := s.setGlobalProxy(*req.GlobalProxy); err != nil {
			return dto.Settings{}, apperrors.New(apperrors.Invalid, err.Error())
		}
		changed = true // capture-off egress is baked into agents at build time → rebuild
	}
	if req.WebSearchEnabled != nil || req.WebSearchBackend != nil || req.BraveKey != nil || req.TavilyKey != nil || req.WebSearchProxy != nil {
		// Fill unspecified fields from current state so a partial PUT doesn't reset them.
		on, backend, _, _, _ := s.webSearch()
		if req.WebSearchEnabled != nil {
			on = *req.WebSearchEnabled
		}
		if req.WebSearchBackend != nil {
			backend = *req.WebSearchBackend
		}
		if err := s.setWebSearch(on, backend, req.BraveKey, req.TavilyKey, req.WebSearchProxy); err != nil {
			return dto.Settings{}, err
		}
		changed = true
	}
	if changed {
		if err := s.models.Rebuild(); err != nil {
			return dto.Settings{}, err
		}
	}
	return s.Get(ctx)
}

func (s *service) setWorkers(n int) error {
	if n <= 0 {
		return fmt.Errorf("workers 必须 >0")
	}
	return s.store.SetSetting(settingWorkers, strconv.Itoa(n))
}

func (s *service) setConcurrency(enabled bool, limit int) error {
	if limit < 1 {
		limit = defaultConcurrencyLimit
	}
	if err := s.store.SetSetting(settingConcurrencyLimit, strconv.Itoa(limit)); err != nil {
		return err
	}
	return s.store.SetSetting(settingConcurrencyOn, strconv.FormatBool(enabled))
}

func (s *service) setLLMRecordEnabled(on bool) error {
	if err := s.store.SetBool(settingLLMRecord, on); err != nil {
		return err
	}
	s.models.SetRecordingEnabled(on)
	return nil
}

func (s *service) setTrafficEnabled(on bool) error {
	if err := s.store.SetBool(settingTrafficCapture, on); err != nil {
		return err
	}
	s.state.PublishTraffic(on)
	syncBrowserMCPProxy(s.mcp, s.proxy)
	return nil
}

func (s *service) setGlobalProxy(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw != "" {
		if _, err := trafficproxy.ValidateProxyURL(raw); err != nil {
			return err
		}
	}
	if err := s.store.SetSetting(settingGlobalProxy, raw); err != nil {
		return err
	}
	s.state.PublishGlobalProxy(raw)
	if err := s.proxy.SetUpstreamProxy(raw); err != nil {
		return err
	}
	syncBrowserMCPProxy(s.mcp, s.proxy)
	return nil
}

func (s *service) setWebSearch(on bool, backend string, braveKey, tavilyKey, proxy *string) error {
	backend = normalizeWebSearchBackend(backend)
	if err := s.store.SetBool(settingWebSearchOn, on); err != nil {
		return err
	}
	if err := s.store.SetSetting(settingWebSearchBackend, backend); err != nil {
		return err
	}
	s.state.Publish(dto.WebSearchUpdate{Enabled: &on, Backend: &backend})
	if braveKey != nil {
		if err := s.store.SetSetting(settingBraveKey, *braveKey); err != nil {
			return err
		}
		s.state.Publish(dto.WebSearchUpdate{BraveKey: braveKey})
	}
	if tavilyKey != nil {
		if err := s.store.SetSetting(settingTavilyKey, *tavilyKey); err != nil {
			return err
		}
		s.state.Publish(dto.WebSearchUpdate{TavilyKey: tavilyKey})
	}
	if proxy != nil {
		p := strings.TrimSpace(*proxy)
		if err := s.store.SetSetting(settingWebSearchProxy, p); err != nil {
			return err
		}
		s.state.Publish(dto.WebSearchUpdate{Proxy: &p})
	}
	return nil
}
