package settings

const (
	settingTrafficCapture           = "traffic_capture"
	settingAgentTrafficBinding      = "agent_traffic_binding"
	settingWebSearchOn              = "web_search_enabled"
	settingWebSearchBackend         = "web_search_backend"
	settingBraveKey                 = "brave_search_api_key"
	settingTavilyKey                = "tavily_search_api_key"
	settingWebSearchProxy           = "web_search_proxy"
	settingGlobalProxy              = "global_proxy"
	settingWorkers                  = "workers"
	settingLLMRecord                = "llm_record"
	settingLLMPoolOn                = "llm_pool_enabled"
	settingLLMPoolBindFallback      = "llm_pool_bind_fallback"
	settingConcurrencyOn            = "task_concurrency_enabled"
	settingConcurrencyLimit         = "task_concurrency_limit"
	settingNoaCompaction            = "noa_compaction"
	defaultWebSearchBackend         = "ddgs"
	defaultWorkers                  = 3
	defaultConcurrencyLimit         = 5
	settingConstraintsInjectPlanner = "constraints_inject_planner"
	settingConstraintsInjectWorker  = "constraints_inject_worker"
	settingNotifyEnabled            = "notify_enabled"
	settingNotifyPublicBaseURL      = "notify_public_base_url"
	settingNotifyDigestMinutes      = "notify_digest_interval_min"
	notifyDefaultDigestMinutes      = 30
	settingPythonInterp             = "python_interpreter"
)
