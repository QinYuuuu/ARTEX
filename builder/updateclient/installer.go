package updateclient

import (
	"context"
	"runtime"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/selfupdate"
)

// Installer adapts the existing on-disk update protocol without changing its format.
type Installer interface {
	Environment() dto.UpdateEnvironment
	Stage(context.Context, string, *dto.Release, string, func(string, int, string)) error
	Rollback() error
}

type installer struct{}

func NewInstaller() Installer { return installer{} }

func (installer) Environment() dto.UpdateEnvironment {
	return dto.UpdateEnvironment{OS: runtime.GOOS, Arch: runtime.GOARCH,
		InDocker: selfupdate.InDocker(), HasBackup: selfupdate.HasBackup()}
}

func (installer) Stage(ctx context.Context, proxy string, rel *dto.Release, current string, progress func(string, int, string)) error {
	client := selfupdate.NewClient(proxy)
	defer client.CloseIdleConnections()
	return selfupdate.Stage(ctx, client, rel, current, func(phase selfupdate.Phase, percent int, message string) {
		progress(string(phase), percent, message)
	})
}

func (installer) Rollback() error { return selfupdate.Rollback() }

func CompareVersions(current, latest string) (int, bool) {
	return selfupdate.CompareVersions(current, latest)
}
