// Package update owns update exclusion, progress subscriptions and workers.
package update

import (
	"context"
	"errors"
	"io"
	"log"
	"slices"
	"sync"
	"time"

	"github.com/Autumn-27/artex/builder/updateclient"
	"github.com/Autumn-27/artex/common/dto"
)

var (
	ErrBusy    = errors.New("update is running")
	ErrStopped = errors.New("update runtime is not running")
)

type Installation struct {
	Current, Proxy string
	Release        dto.Release
}

type Runtime interface {
	Boot() dto.UpdateBootState
	Apply(Installation) error
	Rollback() error
	Open() dto.UpdateStream
	Next(context.Context, uint64) (dto.UpdateProgress, error)
	Close(uint64)
}

type runtime struct {
	installer     updateclient.Installer
	mu            sync.Mutex
	ctx           context.Context
	cancel        context.CancelFunc
	wg            sync.WaitGroup
	stopped       bool
	boot          dto.UpdateBootState
	running       bool
	cur           dto.UpdateProgress
	nextID        uint64
	subs          map[uint64]chan dto.UpdateProgress
	restart       chan struct{}
	restartOnce   sync.Once
	applyDelay    time.Duration
	rollbackDelay time.Duration
}

func newRuntime() *runtime {
	return &runtime{
		installer: updateclient.NewInstaller(),
		cur:       dto.UpdateProgress{Phase: "idle", Percent: -1},
		subs:      make(map[uint64]chan dto.UpdateProgress), restart: make(chan struct{}),
		applyDelay: 1500 * time.Millisecond, rollbackDelay: 500 * time.Millisecond,
	}
}

var shared = newRuntime()

func Get() Runtime                      { return shared }
func RestartRequested() <-chan struct{} { return shared.restart }

// Start is called once by the application lifecycle owner. Constructors only Get.
// The returned stop rejects new work, cancels workers and waits for file users.
func Start(ctx context.Context, boot dto.UpdateBootState) func() {
	shared.start(ctx, boot)
	return shared.stop
}

func (r *runtime) start(ctx context.Context, boot dto.UpdateBootState) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ctx != nil {
		return
	}
	r.ctx, r.cancel = context.WithCancel(ctx)
	r.boot = boot
}

func (r *runtime) stop() {
	r.mu.Lock()
	r.stopped = true
	if r.cancel != nil {
		r.cancel()
	}
	for id, ch := range r.subs {
		delete(r.subs, id)
		close(ch)
	}
	r.mu.Unlock()
	r.wg.Wait()
}

func (r *runtime) Boot() dto.UpdateBootState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.boot
}

// ready is called under mu; the same lock gates wg.Add against stop/Wait.
func (r *runtime) ready() error {
	if r.ctx == nil || r.stopped || r.ctx.Err() != nil {
		return ErrStopped
	}
	if r.running {
		return ErrBusy
	}
	return nil
}

func (r *runtime) Apply(in Installation) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.ready(); err != nil {
		return err
	}
	in.Release.Assets = slices.Clone(in.Release.Assets)
	r.running = true
	r.cur = dto.UpdateProgress{Phase: "downloading", Percent: 0, Message: "准备中…", Version: in.Release.TagName}
	r.fanout()
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		err := r.installer.Stage(r.ctx, in.Proxy, &in.Release, in.Current, r.publish)
		if err != nil {
			log.Printf("[update] 更新失败：%v", err)
		} else {
			log.Printf("[update] %s → %s 已暂存，即将退出以完成换装", in.Current, in.Release.TagName)
		}
		r.finish(err)
		if err == nil {
			r.restartAfter(r.applyDelay)
		}
	}()
	return nil
}

func (r *runtime) Rollback() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.ready(); err != nil {
		return err
	}
	// Keep the exclusion lock through the file operation so apply cannot start
	// between checking running and replacing the executable.
	if err := r.installer.Rollback(); err != nil {
		return err
	}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		r.restartAfter(r.rollbackDelay)
	}()
	return nil
}

func (r *runtime) restartAfter(delay time.Duration) {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-r.ctx.Done():
	case <-timer.C:
		if r.ctx.Err() == nil {
			r.restartOnce.Do(func() { close(r.restart) })
		}
	}
}

func (r *runtime) finish(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.running = false
	if err != nil {
		r.cur = dto.UpdateProgress{Phase: "failed", Percent: -1, Message: "更新失败", Error: err.Error(), Version: r.cur.Version}
	} else {
		r.cur = dto.UpdateProgress{Phase: "staged", Percent: 100, Message: "新版本已就绪，正在重启…", Version: r.cur.Version}
	}
	r.fanout()
}

func (r *runtime) publish(phase string, percent int, message string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cur = dto.UpdateProgress{Phase: phase, Percent: percent, Message: message, Version: r.cur.Version}
	r.fanout()
}

// fanout, Open and Close share mu; slow subscribers never block file work.
func (r *runtime) fanout() {
	for _, ch := range r.subs {
		select {
		case ch <- r.cur:
		default:
		}
	}
}

func (r *runtime) Open() dto.UpdateStream {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextID++
	if !r.stopped {
		r.subs[r.nextID] = make(chan dto.UpdateProgress, 64)
	}
	return dto.UpdateStream{ID: r.nextID, Current: r.cur}
}

func (r *runtime) Next(ctx context.Context, id uint64) (dto.UpdateProgress, error) {
	r.mu.Lock()
	ch := r.subs[id]
	r.mu.Unlock()
	if ch == nil {
		return dto.UpdateProgress{}, io.EOF
	}
	if err := ctx.Err(); err != nil {
		return dto.UpdateProgress{}, err
	}
	select {
	case <-ctx.Done():
		return dto.UpdateProgress{}, ctx.Err()
	case p, ok := <-ch:
		if !ok {
			return dto.UpdateProgress{}, io.EOF
		}
		return p, nil
	}
}

func (r *runtime) Close(id uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ch := r.subs[id]; ch != nil {
		delete(r.subs, id)
		close(ch)
	}
}
