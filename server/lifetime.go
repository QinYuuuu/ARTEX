package server

import (
	"sync"

	"github.com/Autumn-27/artex/internal/lifecycle"
	"github.com/Autumn-27/artex/server/cron"
)

// Lifetime belongs to the application entry point. Its zero value is ready
// for one application. Servers and their workers borrow the same lifetime.
type Lifetime struct {
	users lifecycle.Group
	cron  cron.Manager

	once        sync.Once
	mu          sync.Mutex
	closed      bool
	closeModels func()
	bindings    runtimeReleases
	resources   runtimeReleases
}

// Shutdown seals registration before cancellation. Workers can take the
// registration lock during cleanup, so never hold it while joining them.
func (l *Lifetime) Shutdown(cause error) {
	l.once.Do(func() {
		l.mu.Lock()
		l.closed = true
		closeModels, bindings, resources := l.closeModels, l.bindings, l.resources
		l.closeModels, l.bindings, l.resources = nil, nil, nil
		l.mu.Unlock()

		l.users.Cancel(cause)
		l.cron.Stop()
		l.users.Wait()
		if closeModels != nil {
			closeModels()
		}
		bindings.release()
		resources.release()
	})
}

// runtimeReleases unwinds successful bindings in reverse registration order,
// both on partial startup failure and after the last user has stopped.
type runtimeReleases []func()

func (r *runtimeReleases) add(release func(), err error) error {
	if err != nil {
		return err
	}
	*r = append(*r, release)
	return nil
}

func (r runtimeReleases) release() {
	for i := len(r) - 1; i >= 0; i-- {
		r[i]()
	}
}
