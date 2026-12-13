package dto

// WebSearchTestInput contains unsaved form values for a connectivity check.
type WebSearchTestInput struct {
	Backend   string `json:"web_search_backend"`
	Proxy     string `json:"web_search_proxy"`
	BraveKey  string `json:"brave_search_api_key"`
	TavilyKey string `json:"tavily_search_api_key"`
}

type WebSearchTestResult struct {
	OK      bool   `json:"ok"`
	Error   string `json:"error,omitempty"`
	Count   int    `json:"count,omitempty"`
	Backend string `json:"backend"`
}

// Settings contains the public settings view. Secret values are never returned.
type Settings struct {
	TrafficCapture           bool   `json:"traffic_capture"`
	AgentTrafficBinding      bool   `json:"agent_traffic_binding"`
	LLMRecord                bool   `json:"llm_record"`
	WebSearchEnabled         bool   `json:"web_search_enabled"`
	WebSearchBackend         string `json:"web_search_backend"`
	BraveKeySet              bool   `json:"brave_key_set"`
	TavilyKeySet             bool   `json:"tavily_key_set"`
	WebSearchProxy           string `json:"web_search_proxy"`
	GlobalProxy              string `json:"global_proxy"`
	PythonInterpreter        string `json:"python_interpreter"`
	Workers                  int    `json:"workers"`
	ConcurrencyEnabled       bool   `json:"task_concurrency_enabled"`
	ConcurrencyLimit         int    `json:"task_concurrency_limit"`
	LLMPoolEnabled           bool   `json:"llm_pool_enabled"`
	LLMPoolBindFallback      bool   `json:"llm_pool_bind_fallback"`
	ConstraintsInjectPlanner bool   `json:"constraints_inject_planner"`
	ConstraintsInjectWorker  bool   `json:"constraints_inject_worker"`
	NoaCompaction            bool   `json:"noa_compaction"`
	NotifyEnabled            bool   `json:"notify_enabled"`
	NotifyBaseURL            string `json:"notify_public_base_url"`
	NotifyDigestMins         int    `json:"notify_digest_interval_min"`
}

// SettingsPatch preserves omitted/null versus explicitly supplied zero values.
type SettingsPatch struct {
	TrafficCapture      *bool `json:"traffic_capture"`
	AgentTrafficBinding *bool `json:"agent_traffic_binding"`
	LLMRecord           *bool `json:"llm_record"` // LLM 录制开关（默认关）；即时生效，无需重建 agent
	// Web search. WebSearchEnabled/Backend toggle the tool + backend; BraveKey/TavilyKey
	// are optional — omit (null) to leave a stored key untouched, send "" to clear.
	WebSearchEnabled *bool   `json:"web_search_enabled"`
	WebSearchBackend *string `json:"web_search_backend"`
	BraveKey         *string `json:"brave_search_api_key"`
	TavilyKey        *string `json:"tavily_search_api_key"`
	WebSearchProxy   *string `json:"web_search_proxy"`   // 独立出口代理(http/https/socks5)；null=不改，""=清空
	GlobalProxy      *string `json:"global_proxy"`       // 全局出口代理(http/https/socks5)；null=不改，""=清空(直连)
	PythonInterp     *string `json:"python_interpreter"` // 自定义脚本工具的 python 解释器路径
	Workers          *int    `json:"workers"`            // 并发工作 agent 数(>0)；对之后启动的任务生效
	// 任务并发上限:同时「运行中」的任务数上限。关闭=不限;开启后新建任务超限则排队,有空位自动启动。
	ConcurrencyEnabled *bool `json:"task_concurrency_enabled"`
	ConcurrencyLimit   *int  `json:"task_concurrency_limit"`
	// LLM 轮询(故障转移)开关 + 「绑定配置失败也兜底回轮询链」开关。两者都需要
	// 重建 provider 链才生效，由 settings 组件请求运行时重载。
	LLMPoolEnabled      *bool `json:"llm_pool_enabled"`
	LLMPoolBindFallback *bool `json:"llm_pool_bind_fallback"`
	// 操作约束注入范围开关(默认都开);即时生效(planner/worker 每轮读),无需重建 agent。
	ConstraintsInjectPlanner *bool `json:"constraints_inject_planner"`
	ConstraintsInjectWorker  *bool `json:"constraints_inject_worker"`
	// 实验功能:noa 上下文压缩开关(默认关);每 run 读,对之后启动的 run 生效,无需重建 agent。
	NoaCompaction *bool `json:"noa_compaction"`
	// 漏洞 IM 推送的全局项。三者都由投递引擎每轮读一次，改完即时生效，
	// 不需要重建 agent 或重启。
	NotifyEnabled    *bool   `json:"notify_enabled"`
	NotifyBaseURL    *string `json:"notify_public_base_url"`
	NotifyDigestMins *int    `json:"notify_digest_interval_min"`
}

// SettingsState is a value snapshot of shared capture and egress configuration.
type SettingsState struct {
	TrafficCapture bool
	GlobalProxy    string
}

// WebSearchState is a value snapshot of the shared search configuration.
// It is internal configuration; API responses expose only key-presence flags.
type WebSearchState struct {
	WebSearchEnabled bool
	WebSearchBackend string
	BraveKey         string
	TavilyKey        string
	WebSearchProxy   string
}

// WebSearchOptions contains internal search configuration, including credentials.
// It is never returned by the settings HTTP API.
type WebSearchOptions struct {
	Enabled         bool
	Backend         string
	BraveKey        string
	TavilyKey       string
	Proxy           string
	DeepSeekBaseURL string
	DeepSeekAPIKey  string
	DeepSeekModel   string
}

// WebSearchUpdate publishes only successfully persisted fields.
type WebSearchUpdate struct {
	Enabled   *bool
	Backend   *string
	BraveKey  *string
	TavilyKey *string
	Proxy     *string
}
