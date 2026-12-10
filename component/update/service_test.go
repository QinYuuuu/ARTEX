package update

import (
	"context"
	"errors"
	"testing"

	mocks "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/config"
	settingscompat "github.com/Autumn-27/artex/internal/compat/settings"
	"github.com/Autumn-27/artex/internal/updateruntime"
	"github.com/stretchr/testify/require"
)

func TestConstructorsShareRuntimeAndReleaseCache(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	cleanup, err := settingscompat.Register(cfg, settingscompat.Bindings{
		SnapshotFunc:       func() dto.SettingsState { return dto.SettingsState{} },
		PublishTrafficFunc: func(bool) {}, PublishRecordingFunc: func(bool) {},
		PublishGlobalProxyFunc: func(string) error { return nil },
		PublishSearchFunc:      func(dto.WebSearchUpdate) {}, InvalidateProfilesFunc: func() {},
		RebuildFunc: func() error { return nil }, ReconcileConcurrencyFunc: func() {},
	})
	require.NoError(t, err)
	t.Cleanup(cleanup)
	a, err := New(cfg, "v1.0.0")
	require.NoError(t, err)
	stream := a.OpenStream()
	t.Cleanup(func() { a.CloseStream(stream.ID) })
	b, err := New(cfg, "v1.0.0")
	require.NoError(t, err)
	require.Same(t, a.(*service).runtime, b.(*service).runtime)
	require.Same(t, a.(*service).releases, b.(*service).releases)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	// A second constructor must not discard the first service's subscription.
	_, err = b.Next(ctx, stream.ID)
	require.ErrorIs(t, err, context.Canceled)
}

type fakeSettings struct{ proxy string }

func (f *fakeSettings) Snapshot() dto.SettingsState { return dto.SettingsState{GlobalProxy: f.proxy} }

type fakeInstaller struct {
	env      dto.UpdateEnvironment
	stage    func(context.Context, string, *dto.Release, string, func(string, int, string)) error
	rollback func() error
}

func (f fakeInstaller) Environment() dto.UpdateEnvironment { return f.env }
func (f fakeInstaller) Stage(ctx context.Context, proxy string, rel *dto.Release, current string, publish func(string, int, string)) error {
	return f.stage(ctx, proxy, rel, current, publish)
}
func (f fakeInstaller) Rollback() error { return f.rollback() }

type fakeRuntime struct {
	updateruntime.Runtime
	boot    dto.UpdateBootState
	err     error
	version string
	work    func(context.Context, func(string, int, string)) error
}

func (f *fakeRuntime) Boot() dto.UpdateBootState { return f.boot }
func (f *fakeRuntime) Apply(version string, work func(context.Context, func(string, int, string)) error) error {
	if f.err != nil {
		return f.err
	}
	f.version, f.work = version, work
	return nil
}
func (f *fakeRuntime) Rollback(work func() error) error {
	if f.err != nil {
		return f.err
	}
	return work()
}

func requireKind(t *testing.T, err error, kind apperrors.Kind, message string) {
	t.Helper()
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, kind, app.Kind)
	require.Equal(t, message, app.Message)
}

func TestCheckUsesLiveSettingsEnvironmentAndBoot(t *testing.T) {
	releases := mocks.NewMockRelease(t)
	settings := &fakeSettings{proxy: "first"}
	s := &service{version: "v1.0.0", releases: releases, settings: settings,
		installer: fakeInstaller{env: dto.UpdateEnvironment{OS: "linux", Arch: "arm64", InDocker: true, HasBackup: true}},
		runtime:   &fakeRuntime{boot: dto.UpdateBootState{Detail: "rolled back", RolledBack: true}},
	}
	for _, proxy := range []string{"first", "changed"} {
		settings.proxy = proxy
		in := dto.UpdateCheckInput{Current: "v1.0.0", Proxy: proxy, OS: "linux", Arch: "arm64", InDocker: true, HasBackup: true, BootNotice: "rolled back", RolledBack: true}
		out := dto.UpdateCheckResult{Current: "v1.0.0", Mode: "docker"}
		releases.EXPECT().Check(t.Context(), in, true).Return(out).Once()
		require.Equal(t, out, s.Check(t.Context(), true))
	}
}

func TestApplyValidationAndExclusion(t *testing.T) {
	for _, tc := range []struct {
		name, current, latest string
		fetchErr, runtimeErr  error
		kind                  apperrors.Kind
		message               string
	}{
		{"upstream", "v1.0.0", "v2.0.0", errors.New("offline"), nil, apperrors.Upstream, "offline"},
		{"development", "dev", "v2.0.0", nil, nil, apperrors.Invalid, "当前版本 \"dev\" 不是正式发布版本，已禁用一键更新"},
		{"same", "v2.0.0", "v2.0.0", nil, nil, apperrors.Invalid, "当前已是最新版本 v2.0.0"},
		{"newer", "v3.0.0", "v2.0.0", nil, nil, apperrors.Invalid, "当前已是最新版本 v3.0.0"},
		{"busy", "v1.0.0", "v2.0.0", nil, updateruntime.ErrBusy, apperrors.Conflict, "已有一个更新正在进行中"},
		{"stopped", "v1.0.0", "v2.0.0", nil, updateruntime.ErrStopped, apperrors.Unavailable, updateruntime.ErrStopped.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			releases := mocks.NewMockRelease(t)
			releases.EXPECT().Latest(t.Context(), "proxy", false).Return(&dto.Release{TagName: tc.latest}, tc.fetchErr).Once()
			runtime := &fakeRuntime{err: tc.runtimeErr}
			s := &service{version: tc.current, releases: releases, settings: &fakeSettings{proxy: "proxy"}, runtime: runtime}
			_, err := s.Apply(t.Context())
			requireKind(t, err, tc.kind, tc.message)
			require.Nil(t, runtime.work)
		})
	}
}

func TestApplyStagesCachedReleaseWithBackgroundContext(t *testing.T) {
	for _, stageErr := range []error{nil, errors.New("bad checksum")} {
		releases := mocks.NewMockRelease(t)
		request, cancel := context.WithCancel(t.Context())
		rel := &dto.Release{TagName: "v2.0.0"}
		releases.EXPECT().Latest(request, "proxy", false).Return(rel, nil).Once()
		runtime := &fakeRuntime{}
		settings := &fakeSettings{proxy: "proxy"}
		s := &service{version: "v1.0.0", releases: releases, settings: settings, runtime: runtime,
			installer: fakeInstaller{stage: func(ctx context.Context, proxy string, got *dto.Release, current string, publish func(string, int, string)) error {
				require.NoError(t, ctx.Err())
				require.Same(t, rel, got)
				require.Equal(t, "proxy", proxy)
				require.Equal(t, "v1.0.0", current)
				publish("verifying", -1, "校验中")
				return stageErr
			}},
		}
		out, err := s.Apply(request)
		require.NoError(t, err)
		require.Equal(t, dto.UpdateApplyResult{OK: true, Target: "v2.0.0"}, out)
		require.Equal(t, "v2.0.0", runtime.version)
		cancel()
		settings.proxy = "changed"
		published := false
		err = runtime.work(t.Context(), func(phase string, pct int, msg string) {
			published = true
			require.Equal(t, "verifying", phase)
			require.Equal(t, -1, pct)
			require.Equal(t, "校验中", msg)
		})
		require.Equal(t, stageErr, err)
		require.True(t, published)
	}
}

func TestRollbackErrorsAndSuccess(t *testing.T) {
	runtime := &fakeRuntime{err: updateruntime.ErrBusy}
	s := &service{runtime: runtime, installer: fakeInstaller{rollback: func() error { return errors.New("no backup") }}}
	requireKind(t, s.Rollback(t.Context()), apperrors.Conflict, "更新正在进行中，无法回滚")
	runtime.err = nil
	requireKind(t, s.Rollback(t.Context()), apperrors.Invalid, "no backup")
	s.installer = fakeInstaller{rollback: func() error { return nil }}
	require.NoError(t, s.Rollback(t.Context()))
}
