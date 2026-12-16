package hosttool

import (
	"encoding/json"
	"testing"

	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

func TestTrafficToolsShareDefaultsAndRespectCaptureSwitch(t *testing.T) {
	catalog := mockdb.NewMockToolStore(t)
	catalog.EXPECT().ListCustomTools().Return(nil, nil).Times(3)
	svc := mockcomponent.NewMockTraffic(t)
	p := &Provider{platform: Platform{Catalog: catalog}, traffic: Traffic{Service: svc}}
	state := mockruntime.NewMockSettingsState(t)
	state.EXPECT().RuntimeSnapshot().Return(dto.SettingsState{}).Once()
	state.EXPECT().RuntimeSnapshot().Return(dto.SettingsState{TrafficCapture: true}).Once()
	state.EXPECT().RuntimeSnapshot().Return(dto.SettingsState{}).Once()
	p.runner.Proxy.Settings = state
	disabled, _ := p.Tools()
	enabled, _ := p.Tools()
	defaults := TrafficDefaults()
	require.Len(t, defaults, 3)
	require.Len(t, enabled, len(disabled)+3)
	for i, name := range []string{"traffic_search", "traffic_get", "traffic_blob"} {
		require.Equal(t, name, enabled[i].Name())
		raw, err := json.Marshal(enabled[i].InputSchema())
		require.NoError(t, err)
		require.Equal(t, name, defaults[i].Key)
		require.Equal(t, enabled[i].Description(), defaults[i].Description)
		require.JSONEq(t, string(raw), string(defaults[i].Schema))
		require.Equal(t, []string{"worker"}, defaults[i].Agents)
	}
	again, _ := p.Tools()
	require.Len(t, again, len(disabled))
}

func TestTrafficToolResults(t *testing.T) {
	svc := mockcomponent.NewMockTraffic(t)
	tools := Traffic{Service: svc}.Tools()
	call := func(i int, input string) string {
		t.Helper()
		result, err := tools[i].Call(t.Context(), json.RawMessage(input), nil)
		require.NoError(t, err)
		require.False(t, result.IsError)
		return result.Content[0].Text
	}
	svc.EXPECT().Search(t.Context(), dto.TrafficSearch{Host: "example.com", BodyContains: "text", Limit: 2}).Return([]dto.TrafficMatch{{ID: "one", Method: "GET", URL: "url", Status: 200, RespLen: 20}}, nil).Once()
	require.JSONEq(t, `[{"id":"one","method":"GET","url":"url","status":200,"resp_len":20}]`, call(0, `{"host":"example.com","body_contains":"text","limit":2}`))
	svc.EXPECT().Exchange(t.Context(), "one").Return(dto.TrafficDetail{Request: "req", Response: "resp"}, nil).Once()
	require.Equal(t, "=== REQUEST ===\nreq\n\n=== RESPONSE ===\nresp", call(1, `{"id":"one"}`))
	svc.EXPECT().BlobRange(t.Context(), "hash", int64(4), int64(2)).Return(dto.TrafficChunk{Data: []byte{0, 255}, Total: 7}, nil).Once()
	require.Equal(t, "[offset=4 本次=2 总长=7]\n二进制内容，以十六进制展示前 512 字节：\n00ff", call(2, `{"hash":"hash","offset":4,"length":2}`))
}
