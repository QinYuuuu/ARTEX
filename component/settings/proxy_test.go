package settings

import (
	"context"
	"encoding/json"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestBrowserSyncUsesPublishedSettingsAndPreservesOtherFields(t *testing.T) {
	f := newFixture(t)
	store := mockdb.NewMockMCPStore(t)
	f.s.mcp = store
	other := &db.MCPServer{Name: "other"}
	browser := &db.MCPServer{ID: 4, Name: "browser", Args: json.RawMessage(`["--keep","--proxy-server=old","--proxy-bypass","old"]`), Env: json.RawMessage(`{"KEEP":"yes","NODE_EXTRA_CA_CERTS":"old"}`)}
	store.EXPECT().List(mock.Anything).Return([]*db.MCPServer{other, browser}, nil).Times(3)
	store.EXPECT().Save(mock.Anything, mock.Anything).RunAndReturn(func(_ context.Context, row *db.MCPServer) (int64, error) {
		require.Same(t, browser, row)
		f.events = append(f.events, "sync")
		return row.ID, nil
	}).Times(3)

	for _, address := range []string{"http://localhost:8080", "http://localhost:8080", ""} {
		f.events = nil
		f.expectUpstreamProxy(address, nil)
		f.proxy.EXPECT().Snapshot().RunAndReturn(func() (string, string) {
			return f.runtime.GlobalProxy, ""
		}).Once()
		_, err := f.s.Update(t.Context(), dto.SettingsPatch{GlobalProxy: &address})
		require.NoError(t, err)
		require.Equal(t, []string{"write:" + settingGlobalProxy, "publish:proxy", "apply:" + address, "sync", "rebuild"}, f.events)
		require.JSONEq(t, `{"KEEP":"yes"}`, string(browser.Env))
		if address == "" {
			require.JSONEq(t, `["--keep"]`, string(browser.Args))
		} else {
			require.JSONEq(t, `["--keep","--proxy-server","http://localhost:8080"]`, string(browser.Args))
		}
	}
	require.Equal(t, &db.MCPServer{Name: "other"}, other)
}

func TestBrowserSyncUsesCaptureProxyAndCAFromSameSnapshot(t *testing.T) {
	f := newFixture(t)
	store := mockdb.NewMockMCPStore(t)
	f.s.mcp = store
	browser := &db.MCPServer{ID: 4, Name: "browser"}
	store.EXPECT().List(mock.Anything).Return([]*db.MCPServer{browser}, nil).Once()
	f.proxy.EXPECT().Snapshot().Return("http://capture:8080", "capture.pem").Once()
	store.EXPECT().Save(mock.Anything, browser).Return(browser.ID, nil).Once()

	_, err := f.s.Update(t.Context(), dto.SettingsPatch{TrafficCapture: ptr(true)})
	require.NoError(t, err)
	require.JSONEq(t, `["--proxy-server","http://capture:8080"]`, string(browser.Args))
	require.JSONEq(t, `{"NODE_EXTRA_CA_CERTS":"capture.pem"}`, string(browser.Env))
}
