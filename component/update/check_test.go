package update

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	mockclient "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/updateclient"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestCheckResultAndRequestContext(t *testing.T) {
	client := mockclient.NewMockClient(t)
	published := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	client.EXPECT().Latest(mock.MatchedBy(func(ctx context.Context) bool {
		deadline, ok := ctx.Deadline()
		return ok && time.Until(deadline) > 0 && time.Until(deadline) <= releaseTimeout
	}), "http://proxy.invalid:8080").Return(&dto.Release{
		TagName: "v1.2.0", PublishedAt: published,
		Assets: []dto.ReleaseAsset{{Name: "artex-1.2.0-linux-amd64.zip", Size: 0}},
	}, nil).Once()
	settings := mockruntime.NewMockSettingsState(t)
	settings.EXPECT().RuntimeSnapshot().Return(dto.SettingsState{GlobalProxy: "http://proxy.invalid:8080"}).Once()
	s := &service{
		version: "v1.1.0", releases: &releaseCache{client: client}, settings: settings,
		installer: fakeInstaller{env: dto.UpdateEnvironment{OS: "linux", Arch: "amd64", InDocker: true, HasBackup: true}},
		runtime:   &fakeRuntime{boot: dto.UpdateBootState{Detail: "restored", RolledBack: true}},
	}
	out := s.Check(t.Context(), false)
	require.Empty(t, out.Error)
	require.True(t, out.HasUpdate)
	require.True(t, out.Comparable)
	require.True(t, out.AssetAvailable)
	require.Equal(t, published.Format(time.RFC3339), out.PublishedAt)
	b, err := json.Marshal(out)
	require.NoError(t, err)
	var wire map[string]any
	require.NoError(t, json.Unmarshal(b, &wire))
	require.Equal(t, "docker", wire["mode"])
	require.Equal(t, "restored", wire["boot_notice"])
	require.Equal(t, true, wire["rolled_back"])
	require.Equal(t, "", wire["notes"])
	require.Equal(t, float64(0), wire["size"])
	require.NotContains(t, wire, "error")
	require.NotContains(t, wire, "reason")
}

func TestCheckVersionAndMissingAsset(t *testing.T) {
	for _, tc := range []struct {
		current            string
		comparable, update bool
	}{
		{"dev", false, false}, {"v1.2.0", true, false},
		{"v1.3.0", true, false}, {"v1.1.0", true, true},
	} {
		t.Run(tc.current, func(t *testing.T) {
			client := mockclient.NewMockClient(t)
			client.EXPECT().Latest(mock.Anything, "").Return(&dto.Release{TagName: "v1.2.0"}, nil).Once()
			settings := mockruntime.NewMockSettingsState(t)
			settings.EXPECT().RuntimeSnapshot().Return(dto.SettingsState{}).Once()
			s := &service{
				version: tc.current, releases: &releaseCache{client: client}, settings: settings,
				installer: fakeInstaller{env: dto.UpdateEnvironment{OS: "linux", Arch: "arm64"}},
				runtime:   &fakeRuntime{},
			}
			out := s.Check(t.Context(), false)
			require.Equal(t, tc.comparable, out.Comparable)
			require.Equal(t, tc.update, out.HasUpdate)
			require.Equal(t, !tc.comparable, out.Reason != "")
			require.False(t, out.AssetAvailable)
			b, err := json.Marshal(out)
			require.NoError(t, err)
			var wire map[string]any
			require.NoError(t, json.Unmarshal(b, &wire))
			require.NotContains(t, wire, "size")
			require.NotContains(t, wire, "published_at")
			require.Equal(t, false, wire["asset_available"])
		})
	}
}

func TestCheckFailureOmitsReleaseFields(t *testing.T) {
	client := mockclient.NewMockClient(t)
	client.EXPECT().Latest(mock.Anything, "").Return(nil, errors.New("offline")).Once()
	settings := mockruntime.NewMockSettingsState(t)
	settings.EXPECT().RuntimeSnapshot().Return(dto.SettingsState{}).Once()
	s := &service{version: "v1.0.0", releases: &releaseCache{client: client}, settings: settings, installer: fakeInstaller{}, runtime: &fakeRuntime{}}
	out := s.Check(t.Context(), false)
	require.Equal(t, "offline", out.Error)
	b, err := json.Marshal(out)
	require.NoError(t, err)
	var wire map[string]any
	require.NoError(t, json.Unmarshal(b, &wire))
	require.Equal(t, "v1.0.0", wire["current"])
	for _, field := range []string{"latest", "notes", "has_update", "asset_available", "comparable"} {
		require.NotContains(t, wire, field)
	}
}
