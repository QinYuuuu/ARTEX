package update

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/builder/updateclient"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

type testInstaller struct {
	updateclient.Installer
	stage    func(context.Context, func(string, int, string)) error
	rollback func() error
}

func (i testInstaller) Stage(ctx context.Context, proxy string, rel *dto.Release, current string, publish func(string, int, string)) error {
	if proxy != "proxy" || current != "v1" || rel.TagName == "" {
		return errors.New("unexpected installation")
	}
	return i.stage(ctx, publish)
}

func (i testInstaller) Rollback() error { return i.rollback() }
func install(version string) Installation {
	return Installation{Current: "v1", Proxy: "proxy", Release: dto.Release{TagName: version}}
}

func testRuntime(t *testing.T) *runtime {
	t.Helper()
	r := newRuntime()
	r.start(context.Background(), dto.UpdateBootState{Detail: "boot", RolledBack: true})
	t.Cleanup(r.stop)
	return r
}

func next(t *testing.T, r *runtime, id uint64) dto.UpdateProgress {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	p, err := r.Next(ctx, id)
	require.NoError(t, err)
	return p
}

func TestApplyExclusionFailureAndRetry(t *testing.T) {
	r := testRuntime(t)
	stream := r.Open()
	require.Equal(t, dto.UpdateProgress{Phase: "idle", Percent: -1}, stream.Current)
	finish := make(chan struct{})
	t.Cleanup(func() { close(finish) })
	r.installer = testInstaller{stage: func(ctx context.Context, publish func(string, int, string)) error {
		publish("verifying", -1, "校验中")
		select {
		case <-finish:
		case <-ctx.Done():
		}
		return errors.New("checksum mismatch")
	}}
	require.NoError(t, r.Apply(install("v2.0.0")))
	require.ErrorIs(t, r.Apply(install("v3.0.0")), ErrBusy)
	require.ErrorIs(t, r.Rollback(), ErrBusy)
	require.Equal(t, "downloading", next(t, r, stream.ID).Phase)
	require.Equal(t, "verifying", next(t, r, stream.ID).Phase)
	finish <- struct{}{}
	p := next(t, r, stream.ID)
	require.Equal(t, dto.UpdateProgress{Phase: "failed", Percent: -1, Message: "更新失败", Version: "v2.0.0", Error: "checksum mismatch"}, p)
	select {
	case <-r.restart:
		t.Fatal("failed update requested restart")
	default:
	}
	r.applyDelay = 0 // The failed worker never reads the delay.
	r.installer = testInstaller{stage: func(context.Context, func(string, int, string)) error { return nil }}
	require.NoError(t, r.Apply(install("v2.0.0")))
	require.Equal(t, "downloading", next(t, r, stream.ID).Phase)
	require.Equal(t, "staged", next(t, r, stream.ID).Phase)
	select {
	case <-r.restart:
	case <-time.After(time.Second):
		t.Fatal("no restart")
	}
}

func TestStopCancelsAndWaitsForWorker(t *testing.T) {
	r := testRuntime(t)
	stream := r.Open()
	workerDone := make(chan struct{})
	r.installer = testInstaller{stage: func(ctx context.Context, _ func(string, int, string)) error {
		<-ctx.Done()
		defer close(workerDone)
		return ctx.Err()
	}}
	require.NoError(t, r.Apply(install("v2")))
	r.stop()
	select {
	case <-workerDone:
	default:
		t.Fatal("stop returned before worker")
	}
	require.ErrorIs(t, r.Apply(install("v3")), ErrStopped)
	require.ErrorIs(t, r.Rollback(), ErrStopped)
	_, err := r.Next(t.Context(), stream.ID)
	require.ErrorIs(t, err, io.EOF)
	select {
	case <-r.restart:
		t.Fatal("cancellation requested restart")
	default:
	}
}

func TestRestartDelayCanceledAndBootNotReset(t *testing.T) {
	r := testRuntime(t)
	r.start(t.Context(), dto.UpdateBootState{})
	require.Equal(t, dto.UpdateBootState{Detail: "boot", RolledBack: true}, r.Boot())
	r.rollbackDelay = time.Hour
	r.installer = testInstaller{rollback: func() error { return nil }}
	require.NoError(t, r.Rollback())
	r.stop()
	select {
	case <-r.restart:
		t.Fatal("stop did not cancel restart timer")
	default:
	}
}

func TestRollbackFailureAndRestart(t *testing.T) {
	r := testRuntime(t)
	r.installer = testInstaller{rollback: func() error { return errors.New("no backup") }}
	require.EqualError(t, r.Rollback(), "no backup")
	select {
	case <-r.restart:
		t.Fatal("failed rollback requested restart")
	default:
	}
	r.rollbackDelay = 0
	r.installer = testInstaller{rollback: func() error { return nil }}
	require.NoError(t, r.Rollback())
	select {
	case <-r.restart:
	case <-time.After(time.Second):
		t.Fatal("no rollback restart")
	}
}

func TestSlowSubscribersAndConcurrentClose(t *testing.T) {
	r := testRuntime(t)
	stream := r.Open()
	for range 1000 {
		r.publish("downloading", 50, "")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := r.Next(ctx, stream.ID)
	require.ErrorIs(t, err, context.Canceled)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			s := r.Open()
			r.publish("verifying", -1, "")
			r.Close(s.ID)
			r.Close(s.ID)
		})
	}
	wg.Wait()
	r.Close(stream.ID)
	require.Empty(t, r.subs)
}

func TestStopRacingWithApply(t *testing.T) {
	for range 30 {
		r := testRuntime(t)
		r.installer = testInstaller{stage: func(ctx context.Context, _ func(string, int, string)) error { <-ctx.Done(); return ctx.Err() }}
		var wg sync.WaitGroup
		wg.Go(func() {
			err := r.Apply(install("v2"))
			if err != nil {
				require.ErrorIs(t, err, ErrStopped)
			}
		})
		r.stop()
		wg.Wait()
	}
}
