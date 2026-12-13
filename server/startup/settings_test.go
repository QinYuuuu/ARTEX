package startup

import (
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestReadSettingsDefaults(t *testing.T) {
	runtime, search := readSettings(nil)
	require.Equal(t, dto.SettingsState{}, runtime)
	require.Equal(t, dto.WebSearchState{WebSearchBackend: "ddgs"}, search)

	store := mockdb.NewMockSettingsStore(t)
	store.EXPECT().GetBool("traffic_capture", false).Return(false).Once()
	store.EXPECT().GetBool("web_search_enabled", false).Return(false).Once()
	store.EXPECT().GetSetting(mock.Anything).Return("", false, errors.New("unreadable")).Times(5)
	runtime, search = readSettings(store)
	require.Equal(t, dto.SettingsState{}, runtime)
	require.Equal(t, dto.WebSearchState{WebSearchBackend: "ddgs"}, search)
}

func TestReadSettingsPreservesSecretsAndBackend(t *testing.T) {
	for _, backend := range []string{"tavily", "", " custom "} {
		t.Run(backend, func(t *testing.T) {
			store := mockdb.NewMockSettingsStore(t)
			store.EXPECT().GetBool("traffic_capture", false).Return(true).Once()
			store.EXPECT().GetBool("web_search_enabled", false).Return(true).Once()
			values := map[string]string{
				"web_search_backend": backend, "brave_search_api_key": " brave ",
				"tavily_search_api_key": " tavily\n", "web_search_proxy": " http://search:80 ",
				"global_proxy": " http://global:80 ",
			}
			for key, value := range values {
				store.EXPECT().GetSetting(key).Return(value, true, nil).Once()
			}
			runtime, search := readSettings(store)
			require.Equal(t, dto.SettingsState{TrafficCapture: true, GlobalProxy: "http://global:80"}, runtime)
			if backend == "" {
				backend = "ddgs"
			}
			require.Equal(t, dto.WebSearchState{WebSearchEnabled: true, WebSearchBackend: backend,
				BraveKey: " brave ", TavilyKey: " tavily\n", WebSearchProxy: " http://search:80 "}, search)
		})
	}
}
