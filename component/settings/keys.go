package settings

import (
	"github.com/Autumn-27/artex/builder/python"
	settingsruntime "github.com/Autumn-27/artex/internal/runtime/settings"
)

const (
	defaultConcurrencyLimit         = settingsruntime.DefaultConcurrencyLimit
	settingTrafficCapture           = "traffic_capture"
	settingAgentTrafficBinding      = settingsruntime.AgentTrafficBindingKey
	settingWebSearchOn              = "web_search_enabled"
	settingWebSearchBackend         = "web_search_backend"
	settingBraveKey                 = "brave_search_api_key"
	settingTavilyKey                = "tavily_search_api_key"
	settingWebSearchProxy           = "web_search_proxy"
	settingGlobalProxy              = "global_proxy"
	settingWorkers                  = settingsruntime.WorkersKey
	settingLLMRecord                = "llm_record"
	settingLLMPoolOn                = "llm_pool_enabled"
	settingLLMPoolBindFallback      = "llm_pool_bind_fallback"
	settingConcurrencyOn            = settingsruntime.ConcurrencyEnabledKey
	settingConcurrencyLimit         = settingsruntime.ConcurrencyLimitKey
	settingNoaCompaction            = settingsruntime.NoaCompactionKey
	settingConstraintsInjectPlanner = settingsruntime.ConstraintsInjectPlannerKey
	settingConstraintsInjectWorker  = settingsruntime.ConstraintsInjectWorkerKey
	settingNotifyEnabled            = "notify_enabled"
	settingNotifyPublicBaseURL      = "notify_public_base_url"
	settingNotifyDigestMinutes      = "notify_digest_interval_min"
	settingPythonInterp             = python.InterpreterSetting
)
