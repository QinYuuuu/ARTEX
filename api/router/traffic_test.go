package router

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	traffichandler "github.com/Autumn-27/artex/api/handler/traffic"
	"github.com/Autumn-27/artex/common/dto"
	trafficcomponent "github.com/Autumn-27/artex/component/traffic"
	"github.com/Autumn-27/artex/config"
	trafficcompat "github.com/Autumn-27/artex/internal/compat/traffic"
	"github.com/Autumn-27/artex/traffic"
	"github.com/stretchr/testify/require"
)

func TestTrafficRoutesDisabled(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	release, err := trafficcompat.Register(cfg, trafficcompat.Bindings{SourceFunc: func() *traffic.Traffic { return nil }, StateFunc: func() dto.TrafficState { return dto.TrafficState{} }})
	require.NoError(t, err)
	defer release()
	for range 2 {
		h, err := traffichandler.New(cfg)
		require.NoError(t, err)
		mux := http.NewServeMux()
		registerTrafficRoutes(mux, h)
		for _, tc := range []struct {
			method, path string
			status       int
		}{
			{"GET", "/api/traffic", 200}, {"GET", "/api/traffic/hosts", 200}, {"DELETE", "/api/traffic", 404}, {"DELETE", "/api/traffic/hosts", 404},
			{"DELETE", "/api/traffic/all", 404}, {"GET", "/api/traffic/exchange", 404}, {"GET", "/api/traffic/blob", 404}, {"POST", "/api/traffic", 405},
		} {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, strings.NewReader("{")))
			require.Equal(t, tc.status, w.Code, tc.path)
			if tc.method == "GET" && tc.path == "/api/traffic" {
				require.JSONEq(t, `{"enabled":false,"exchanges":[]}`, w.Body.String())
			}
			if tc.path == "/api/traffic/hosts" && tc.method == "GET" {
				require.JSONEq(t, `{"hosts":[]}`, w.Body.String())
			}
			if tc.status == 404 {
				require.JSONEq(t, `{"error":"traffic disabled"}`, w.Body.String())
			}
		}
	}
}
func TestTrafficRoutesSQLite(t *testing.T) {
	dir := t.TempDir()
	tr, err := traffic.Open(dir, "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, tr.Close()) })
	cfg := &config.Config{RuntimeID: t.Name()}
	state := dto.TrafficState{Enabled: true, Proxy: tr.ProxyAddr()}
	release, err := trafficcompat.Register(cfg, trafficcompat.Bindings{SourceFunc: func() *traffic.Traffic { return tr }, StateFunc: func() dto.TrafficState { return state }})
	require.NoError(t, err)
	t.Cleanup(release)
	h, err := traffichandler.New(cfg)
	require.NoError(t, err)
	mux := http.NewServeMux()
	registerTrafficRoutes(mux, h)
	request := func(method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		require.Equal(t, status, w.Code, w.Body.String())
		return w
	}
	require.JSONEq(t, `{"hosts":null}`, request("GET", "/api/traffic/hosts", "", 200).Body.String())
	for i, host := range []string{"api.example.com", "api.example.com.cn", "other.test"} {
		id := fmt.Sprintf("flow%d", i)
		_, err = tr.DB().Exec(`INSERT INTO exchanges(id,ts,host,method,url_template,url,status,content_type,req_len,resp_len,path) VALUES(?, ?, ?, 'GET', '/path', ?, 200, 'text/plain', 0, 3, '')`, id, 100+i, host, "http://"+host+"/path")
		require.NoError(t, err)
		_, err = tr.DB().Exec(`INSERT INTO exchange_bodies(id,req_head,resp_head,req_body,resp_body) VALUES(?, 'GET /path HTTP/1.1', 'HTTP 200', ?, ?)`, id, []byte{}, []byte("abc"))
		require.NoError(t, err)
	}
	var page dto.TrafficPage
	w := request("GET", "/api/traffic?host=api.example.com&page=-1&size=999", "", 200)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
	require.Equal(t, 2, page.Total)
	require.Equal(t, 3, page.Count)
	require.Equal(t, -1, page.Page)
	require.Equal(t, 999, page.Size)
	require.Len(t, page.Exchanges, 2)
	require.True(t, page.Enabled)
	require.NotContains(t, w.Body.String(), "url_template")
	state.Enabled = false
	state.Proxy = "upstream"
	w = request("GET", "/api/traffic", "", 200)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
	require.False(t, page.Enabled)
	require.Equal(t, "upstream", page.Proxy)
	require.Contains(t, request("GET", "/api/traffic/exchange?id=flow0", "", 200).Body.String(), "GET /path HTTP/1.1")
	request("GET", "/api/traffic/exchange", "", 400)
	request("GET", "/api/traffic/exchange?id=missing", "", 404)
	request("DELETE", "/api/traffic?host=%20", "", 400)
	request("DELETE", "/api/traffic/hosts", `{"hosts":[" "]}`, 400)
	request("DELETE", "/api/traffic/hosts", "{", 400)
	require.JSONEq(t, `{"deleted":1}`, request("DELETE", "/api/traffic/hosts", `{"hosts":[" api.example.com ",""]}`, 200).Body.String())
	remaining, err := tr.Count()
	require.NoError(t, err)
	require.Equal(t, 2, remaining)
	request("GET", "/api/traffic/exchange?id=flow1", "", 200)
	require.JSONEq(t, `{"deleted":1}`, request("DELETE", "/api/traffic?host=example.com", "", 200).Body.String())
	// A large body streams without changing bytes or filenames, including the
	// older two-directory blob layout supported by the recorder.
	hash := strings.Repeat("a", 64)
	blobDir := filepath.Join(dir, "_blobs", "sha256", "aa", "aa")
	require.NoError(t, os.MkdirAll(blobDir, 0755))
	blobPath := filepath.Join(blobDir, hash+".bin")
	body := bytes.Repeat([]byte{0, 1, 2, 255}, 20000)
	require.NoError(t, os.WriteFile(blobPath, body, 0600))
	_, err = tr.DB().Exec(`INSERT INTO blob_refs(hash,exchange_id) VALUES(?, 'flow2')`, hash)
	require.NoError(t, err)
	w = request("GET", "/api/traffic/blob?hash="+strings.ToUpper(hash), "", 200)
	require.Equal(t, body, w.Body.Bytes())
	require.Equal(t, "80000", w.Header().Get("Content-Length"))
	require.Equal(t, fmt.Sprintf("attachment; filename=%q", strings.ToUpper(hash)+".bin"), w.Header().Get("Content-Disposition"))
	request("GET", "/api/traffic/blob", "", 400)
	request("GET", "/api/traffic/blob?hash=invalid", "", 404)
	service, err := trafficcomponent.New(cfg)
	require.NoError(t, err)
	opened, err := service.OpenBlob(t.Context(), hash)
	require.NoError(t, err)
	defer service.CloseBlob(opened.ID)
	purge := request("DELETE", "/api/traffic/all", "", 200)
	var deleted dto.TrafficPurge
	require.NoError(t, json.Unmarshal(purge.Body.Bytes(), &deleted))
	require.Equal(t, int64(1), deleted.Deleted)
	_, err = os.Stat(blobPath)
	require.True(t, os.IsNotExist(err))
	var stillReadable []byte
	for {
		part, readErr := service.ReadBlob(t.Context(), opened.ID)
		stillReadable = append(stillReadable, part...)
		if readErr == io.EOF {
			break
		}
		require.NoError(t, readErr)
	}
	require.Equal(t, body, stillReadable, "already-open downloads survive unlink")
	remaining, err = tr.Count()
	require.NoError(t, err)
	require.Zero(t, remaining)
	request("GET", "/api/traffic/blob?hash="+hash, "", 404)
}
