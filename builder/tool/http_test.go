package tool

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestRunHTTPTool functionally exercises the http executor against a local server:
// method/url/header/body templates are rendered from params, the request is sent,
// and the response status+body are returned. No recording proxy → state untouched.
func TestRunHTTPTool(t *testing.T) {
	var gotMethod, gotAuth, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotAuth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.WriteHeader(201)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	spec := HTTPExec{Method: "POST", URL: srv.URL + "/submit?flag={flag}", Headers: map[string]string{"Authorization": "Bearer {token}"}, Body: `{"flag":"{flag}"}`}
	result, err := ExecuteHTTP(t.Context(), spec, map[string]any{"flag": "CTF{x}", "token": "sekret"}, "", "")
	require.NoError(t, err)
	var out struct {
		Status int    `json:"status"`
		Body   string `json:"body"`
	}
	_ = json.Unmarshal([]byte(result), &out)

	if gotMethod != "POST" {
		t.Fatalf("method: %q", gotMethod)
	}
	if gotAuth != "Bearer sekret" {
		t.Fatalf("header template not rendered: %q", gotAuth)
	}
	if gotBody != `{"flag":"CTF{x}"}` {
		t.Fatalf("body template not rendered: %q", gotBody)
	}
	if out.Status != 201 || !strings.Contains(out.Body, `"ok":true`) {
		t.Fatalf("response not captured: %+v", out)
	}
}

func TestRecordingProxySnapshot(t *testing.T) {
	proxy := func(body string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, body) }))
	}
	explicit, live := proxy("explicit"), proxy("live")
	defer explicit.Close()
	defer live.Close()
	spec := HTTPExec{URL: "http://example.invalid", Proxy: explicit.URL, UseRecordingProxy: true}
	for _, tc := range []struct{ addr, want string }{{live.Listener.Addr().String(), "live"}, {"", "explicit"}} {
		got, err := ExecuteHTTP(t.Context(), spec, nil, tc.addr, "")
		require.NoError(t, err)
		require.Contains(t, got, tc.want)
	}
}

func TestHTTPResponseLimitAndCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, strings.Repeat("x", (1<<20)+1))
	}))
	defer srv.Close()
	spec := HTTPExec{URL: srv.URL}
	result, err := ExecuteHTTP(t.Context(), spec, nil, "", "")
	require.NoError(t, err)
	var response struct{ Body string }
	require.NoError(t, json.Unmarshal([]byte(result), &response))
	require.Len(t, response.Body, 1<<20)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = ExecuteHTTP(ctx, spec, nil, "", "")
	require.ErrorIs(t, err, context.Canceled)
}
