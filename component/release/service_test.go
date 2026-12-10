package release

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mockclient "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/updateclient"
	"github.com/Autumn-27/artex/common/contracts"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestNewSharesService(t *testing.T) {
	first := New()
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if New() != first {
				t.Error("constructors returned different release services")
			}
		})
	}
	wg.Wait()
}

func TestConcurrentLatestFetchesOnce(t *testing.T) {
	var calls atomic.Int32
	s := &service{client: fetchFunc(func(ctx context.Context, proxy string) (*contracts.Release, error) {
		calls.Add(1)
		return &contracts.Release{TagName: "v1.2.0"}, nil
	})}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			<-start
			rel, err := s.Latest(t.Context(), "", false)
			if err != nil || rel.TagName != "v1.2.0" {
				t.Errorf("Latest = %v, %v", rel, err)
			}
		})
	}
	close(start)
	wg.Wait()
	require.EqualValues(t, 1, calls.Load())
}

func TestCheckResultAndRequestContext(t *testing.T) {
	client := mockclient.NewMockClient(t)
	published := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	client.EXPECT().Latest(mock.MatchedBy(func(ctx context.Context) bool {
		deadline, ok := ctx.Deadline()
		return ok && time.Until(deadline) > 0 && time.Until(deadline) <= releaseTimeout
	}), "http://proxy.invalid:8080").Return(&contracts.Release{
		TagName: "v1.2.0", PublishedAt: published,
		Assets: []contracts.ReleaseAsset{{Name: "artex-1.2.0-linux-amd64.zip", Size: 0}},
	}, nil).Once()
	s := &service{client: client}
	out := s.Check(t.Context(), contracts.UpdateCheckInput{
		Current: "v1.1.0", Proxy: "http://proxy.invalid:8080", OS: "linux", Arch: "amd64",
		InDocker: true, HasBackup: true, BootNotice: "restored", RolledBack: true,
	}, false)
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
			client.EXPECT().Latest(mock.Anything, "").Return(&contracts.Release{TagName: "v1.2.0"}, nil).Once()
			s := &service{client: client}
			out := s.Check(t.Context(), contracts.UpdateCheckInput{Current: tc.current, OS: "linux", Arch: "arm64"}, false)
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
	s := &service{client: client}
	out := s.Check(t.Context(), contracts.UpdateCheckInput{Current: "v1.0.0"}, false)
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
