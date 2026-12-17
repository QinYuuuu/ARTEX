// Package update validates releases and submits installation requests.
package update

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/Autumn-27/artex/builder/updateclient"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	settingsruntime "github.com/Autumn-27/artex/internal/runtime/settings"
	updateruntime "github.com/Autumn-27/artex/internal/runtime/update"
	"github.com/Autumn-27/artex/selfupdate"
)

type service struct {
	version   string
	releases  *releaseCache
	installer updateclient.Installer
	settings  settingsruntime.State
	runtime   updateruntime.Runtime
}

func New(cfg *config.Config, version string) (component.Update, error) {
	settings, err := settingsruntime.Lookup(cfg)
	if err != nil {
		return nil, err
	}
	return &service{version: version, releases: sharedReleaseCache(), installer: updateclient.NewInstaller(),
		settings: settings, runtime: updateruntime.Get()}, nil
}

func (s *service) Check(ctx context.Context, force bool) dto.UpdateCheckResult {
	boot, env := s.runtime.Boot(), s.installer.Environment()
	out := dto.UpdateCheckResult{
		Current: s.version, Mode: "binary", OS: env.OS, Arch: env.Arch,
		HasBackup: env.HasBackup, Repo: selfupdate.Repo,
		BootNotice: boot.Detail, RolledBack: boot.RolledBack,
	}
	if env.InDocker {
		out.Mode = "docker"
	}
	rel, err := s.releases.latest(ctx, s.settings.RuntimeSnapshot().GlobalProxy, force)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	info := &dto.ReleaseUpdateInfo{
		Latest: rel.TagName, Notes: rel.Body, HTMLURL: rel.HTMLURL,
		Asset: selfupdate.AssetName(rel.TagName, env.OS, env.Arch),
	}
	if !rel.PublishedAt.IsZero() {
		info.PublishedAt = rel.PublishedAt.Format(time.RFC3339)
	}
	if asset, ok := rel.FindAsset(info.Asset); ok {
		info.AssetAvailable = true
		info.Size = &asset.Size
	}
	cmp, comparable := updateclient.CompareVersions(s.version, rel.TagName)
	info.Comparable = comparable
	info.HasUpdate = comparable && cmp < 0
	if !comparable {
		info.Reason = fmt.Sprintf("当前版本 %q 不是正式发布版本，已禁用一键更新", s.version)
	}
	out.ReleaseUpdateInfo = info
	return out
}

func (s *service) Apply(ctx context.Context) (dto.UpdateApplyResult, error) {
	proxy := s.settings.RuntimeSnapshot().GlobalProxy
	// Use the shared cached release that the user saw during check.
	rel, err := s.releases.latest(ctx, proxy, false)
	if err != nil {
		return dto.UpdateApplyResult{}, apperrors.New(apperrors.Upstream, err.Error())
	}
	cmp, comparable := updateclient.CompareVersions(s.version, rel.TagName)
	if !comparable {
		return dto.UpdateApplyResult{}, apperrors.New(apperrors.Invalid, fmt.Sprintf("当前版本 %q 不是正式发布版本，已禁用一键更新", s.version))
	}
	if cmp >= 0 {
		return dto.UpdateApplyResult{}, apperrors.New(apperrors.Invalid, fmt.Sprintf("当前已是最新版本 %s", s.version))
	}
	err = s.runtime.Apply(updateruntime.Installation{Current: s.version, Proxy: proxy, Release: *rel})
	if err != nil {
		return dto.UpdateApplyResult{}, operationError(err, "已有一个更新正在进行中")
	}
	return dto.UpdateApplyResult{OK: true, Target: rel.TagName}, nil
}

func (s *service) Rollback(_ context.Context) error {
	err := s.runtime.Rollback()
	if err != nil {
		return operationError(err, "更新正在进行中，无法回滚")
	}
	log.Printf("[update] 已手动回滚到上一版本，即将退出以完成切换")
	return nil
}

func operationError(err error, busy string) error {
	switch {
	case errors.Is(err, updateruntime.ErrBusy):
		return apperrors.New(apperrors.Conflict, busy)
	case errors.Is(err, updateruntime.ErrStopped):
		return apperrors.New(apperrors.Unavailable, err.Error())
	default:
		return apperrors.New(apperrors.Invalid, err.Error())
	}
}

func (s *service) OpenStream() dto.UpdateStream { return s.runtime.Open() }
func (s *service) Next(ctx context.Context, id uint64) (dto.UpdateProgress, error) {
	return s.runtime.Next(ctx, id)
}
func (s *service) CloseStream(id uint64) { s.runtime.Close(id) }
