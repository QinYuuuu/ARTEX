package update

import (
	"errors"
	"testing"

	mockclient "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/builder/updateclient"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/builder/updateclient"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	updateruntime "github.com/Autumn-27/artex/internal/runtime/update"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

type fakeInstaller struct {
	updateclient.Installer
	env dto.UpdateEnvironment
}

func (f fakeInstaller) Environment() dto.UpdateEnvironment { return f.env }

type fakeRuntime struct {
	updateruntime.Runtime
	boot     dto.UpdateBootState
	err      error
	accepted *updateruntime.Installation
}

func (f *fakeRuntime) Boot() dto.UpdateBootState { return f.boot }
func (f *fakeRuntime) Apply(in updateruntime.Installation) error {
	if f.err == nil {
		f.accepted = &in
	}
	return f.err
}
func (f *fakeRuntime) Rollback() error { return f.err }

func requireKind(t *testing.T, err error, kind apperrors.Kind, message string) {
	t.Helper()
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, kind, app.Kind)
	require.Equal(t, message, app.Message)
}

func TestCheckUsesLiveSettingsEnvironmentAndBoot(t *testing.T) {
	client := mockclient.NewMockClient(t)
	settings := mockruntime.NewMockSettingsState(t)
	s := &service{version: "v1.0.0", releases: &releaseCache{client: client}, settings: settings,
		installer: fakeInstaller{env: dto.UpdateEnvironment{OS: "linux", Arch: "arm64", InDocker: true, HasBackup: true}},
		runtime:   &fakeRuntime{boot: dto.UpdateBootState{Detail: "rolled back", RolledBack: true}},
	}
	for _, proxy := range []string{"first", "changed"} {
		settings.EXPECT().RuntimeSnapshot().Return(dto.SettingsState{GlobalProxy: proxy}).Once()
		client.EXPECT().Latest(mock.Anything, proxy).Return(&dto.Release{TagName: "v2.0.0"}, nil).Once()
		out := s.Check(t.Context(), true)
		require.Empty(t, out.Error)
		require.Equal(t, "v1.0.0", out.Current)
		require.Equal(t, "docker", out.Mode)
		require.Equal(t, "linux", out.OS)
		require.Equal(t, "arm64", out.Arch)
		require.True(t, out.HasBackup)
		require.Equal(t, "rolled back", out.BootNotice)
		require.True(t, out.RolledBack)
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
			client := mockclient.NewMockClient(t)
			client.EXPECT().Latest(mock.Anything, "proxy").Return(&dto.Release{TagName: tc.latest}, tc.fetchErr).Once()
			runtime := &fakeRuntime{err: tc.runtimeErr}
			settings := mockruntime.NewMockSettingsState(t)
			settings.EXPECT().RuntimeSnapshot().Return(dto.SettingsState{GlobalProxy: "proxy"}).Once()
			s := &service{version: tc.current, releases: &releaseCache{client: client}, settings: settings, runtime: runtime}
			_, err := s.Apply(t.Context())
			requireKind(t, err, tc.kind, tc.message)
			require.Nil(t, runtime.accepted)
		})
	}
}

func TestApplySubmitsCachedRelease(t *testing.T) {
	client := mockclient.NewMockClient(t)
	rel := &dto.Release{TagName: "v2.0.0"}
	client.EXPECT().Latest(mock.Anything, "proxy").Return(rel, nil).Once()
	runtime := &fakeRuntime{}
	settings := mockruntime.NewMockSettingsState(t)
	settings.EXPECT().RuntimeSnapshot().Return(dto.SettingsState{GlobalProxy: "proxy"}).Twice()
	cache := &releaseCache{client: client}
	checker := &service{version: "v1.0.0", releases: cache, settings: settings, runtime: runtime, installer: fakeInstaller{}}
	checked := checker.Check(t.Context(), false)
	require.Empty(t, checked.Error)
	require.Equal(t, rel.TagName, checked.Latest)

	s := &service{version: checker.version, releases: cache, settings: settings, runtime: runtime}
	out, err := s.Apply(t.Context())
	require.NoError(t, err)
	require.Equal(t, dto.UpdateApplyResult{OK: true, Target: rel.TagName}, out)
	require.Equal(t, &updateruntime.Installation{Current: s.version, Proxy: "proxy", Release: *rel}, runtime.accepted)
}

func TestRollbackErrorsAndSuccess(t *testing.T) {
	runtime := &fakeRuntime{err: updateruntime.ErrBusy}
	s := &service{runtime: runtime}
	requireKind(t, s.Rollback(t.Context()), apperrors.Conflict, "更新正在进行中，无法回滚")
	runtime.err = errors.New("no backup")
	requireKind(t, s.Rollback(t.Context()), apperrors.Invalid, "no backup")
	runtime.err = nil
	require.NoError(t, s.Rollback(t.Context()))
}
