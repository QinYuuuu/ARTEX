package updateclient

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/selfupdate"
	"github.com/stretchr/testify/require"
)

type transport struct {
	roundTrip func(*http.Request) (*http.Response, error)
	closed    bool
}

func (t *transport) RoundTrip(r *http.Request) (*http.Response, error) { return t.roundTrip(r) }
func (t *transport) CloseIdleConnections()                             { t.closed = true }

func TestLatestUsesUpdateTransportAndClosesConnections(t *testing.T) {
	t.Setenv(selfupdate.GitHubTokenEnv, "test-token")
	for _, tc := range []struct {
		body    string
		wantErr bool
	}{
		{`{"tag_name":"v1.2.0","assets":[]}`, false}, {`{"tag_name":""}`, true},
	} {
		t.Run(tc.body, func(t *testing.T) {
			tr := &transport{roundTrip: func(r *http.Request) (*http.Response, error) {
				require.Equal(t, "https://api.github.com/repos/"+selfupdate.Repo+"/releases/latest", r.URL.String())
				require.Equal(t, "Bearer test-token", r.Header.Get("Authorization"))
				require.Equal(t, "application/vnd.github+json", r.Header.Get("Accept"))
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(tc.body)), Request: r}, nil
			}}
			c := &client{newHTTPClient: func(proxy string) *http.Client {
				require.Equal(t, "http://proxy.invalid:8080", proxy)
				return &http.Client{Transport: tr}
			}}
			rel, err := c.Latest(t.Context(), "http://proxy.invalid:8080")
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				require.Equal(t, "v1.2.0", rel.TagName)
			}
			require.True(t, tr.closed)
		})
	}
}
