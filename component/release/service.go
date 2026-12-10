// Package release owns release caching and update-availability rules.
package release

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Autumn-27/artex/builder/updateclient"
	"github.com/Autumn-27/artex/common/contracts"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/selfupdate"
)

const (
	releaseTTL     = 30 * time.Minute
	releaseErrTTL  = 2 * time.Minute
	releaseTimeout = 20 * time.Second
)

type service struct {
	client updateclient.Client
	mu     sync.Mutex
	rel    *contracts.Release
	err    error
	at     time.Time
}

var shared = sync.OnceValue(func() component.Release {
	return &service{client: updateclient.NewClient()}
})

// New returns the process-wide service. Both update checking and installation
// must use the same cached release. Dependencies are constructed internally.
func New() component.Release { return shared() }

func (s *service) Latest(ctx context.Context, proxy string, force bool) (*contracts.Release, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !force {
		ttl := releaseTTL
		if s.err != nil {
			ttl = releaseErrTTL
		}
		if !s.at.IsZero() && time.Since(s.at) < ttl {
			return s.rel, s.err
		}
	}

	ctx, cancel := context.WithTimeout(ctx, releaseTimeout)
	defer cancel()
	rel, err := s.client.Latest(ctx, proxy)
	// A canceled browser request must not poison the shared cache.
	if err != nil && errors.Is(ctx.Err(), context.Canceled) {
		return s.rel, err
	}
	s.rel, s.err, s.at = rel, err, time.Now()
	return rel, err
}

func (s *service) Check(ctx context.Context, in contracts.UpdateCheckInput, force bool) contracts.UpdateCheckResult {
	out := contracts.UpdateCheckResult{
		Current: in.Current, Mode: "binary", OS: in.OS, Arch: in.Arch,
		HasBackup: in.HasBackup, Repo: selfupdate.Repo,
		BootNotice: in.BootNotice, RolledBack: in.RolledBack,
	}
	if in.InDocker {
		out.Mode = "docker"
	}
	rel, err := s.Latest(ctx, in.Proxy, force)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	info := &contracts.ReleaseUpdateInfo{
		Latest: rel.TagName, Notes: rel.Body, HTMLURL: rel.HTMLURL,
		Asset: selfupdate.AssetName(rel.TagName, in.OS, in.Arch),
	}
	if !rel.PublishedAt.IsZero() {
		info.PublishedAt = rel.PublishedAt.Format(time.RFC3339)
	}
	if asset, ok := rel.FindAsset(info.Asset); ok {
		info.AssetAvailable = true
		info.Size = &asset.Size
	}
	cmp, comparable := selfupdate.CompareVersions(in.Current, rel.TagName)
	info.Comparable = comparable
	info.HasUpdate = comparable && cmp < 0
	if !comparable {
		info.Reason = fmt.Sprintf("当前版本 %q 不是正式发布版本，已禁用一键更新", in.Current)
	}
	out.ReleaseUpdateInfo = info
	return out
}
