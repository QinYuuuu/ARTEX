package startup

import (
	"log"
	"strings"

	"github.com/Autumn-27/artex/common/dto"
	settingscomponent "github.com/Autumn-27/artex/component/settings"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	settingsruntime "github.com/Autumn-27/artex/internal/runtime/settings"
	trafficruntime "github.com/Autumn-27/artex/internal/runtime/traffic"
)

// InitializeSettings loads persisted values once, before publishing runtime
// bindings or accepting requests. Ordinary component construction never resets
// this state. Missing or unreadable settings retain the existing startup defaults.
func InitializeSettings(state *settingsruntime.State) {
	runtime, search := readSettings(db.NewSettingsStore())
	state.PublishTraffic(runtime.TrafficCapture)
	state.Publish(dto.WebSearchUpdate{
		Enabled: &search.WebSearchEnabled, Backend: &search.WebSearchBackend,
		BraveKey: &search.BraveKey, TavilyKey: &search.TavilyKey, Proxy: &search.WebSearchProxy,
	})
	state.PublishGlobalProxy(runtime.GlobalProxy)
}

func readSettings(store db.SettingsStore) (dto.SettingsState, dto.WebSearchState) {
	runtime := dto.SettingsState{}
	search := dto.WebSearchState{WebSearchBackend: "ddgs"}
	if store == nil {
		return runtime, search
	}
	runtime.TrafficCapture = store.GetBool("traffic_capture", false)
	search.WebSearchEnabled = store.GetBool("web_search_enabled", false)
	if backend, ok, _ := store.GetSetting("web_search_backend"); ok && backend != "" {
		search.WebSearchBackend = backend
	}
	search.BraveKey, _, _ = store.GetSetting("brave_search_api_key")
	search.TavilyKey, _, _ = store.GetSetting("tavily_search_api_key")
	search.WebSearchProxy, _, _ = store.GetSetting("web_search_proxy")
	if proxy, ok, _ := store.GetSetting("global_proxy"); ok {
		runtime.GlobalProxy = strings.TrimSpace(proxy)
	}
	return runtime, search
}

// RestoreProxy runs after the listener is registered. Browser capture and
// agents must see the same persisted settings on the first request.
func RestoreProxy(cfg *config.Config, proxy trafficruntime.AgentProxy) {
	InitializeSettings(proxy.Settings)
	addr := proxy.Settings.RuntimeSnapshot().GlobalProxy
	if err := proxy.SetUpstreamProxy(addr); err != nil {
		log.Printf("[proxy] 全局代理 %q 无效，已忽略: %v", addr, err)
	}
	settingscomponent.SyncBrowserProxy(cfg)
}
