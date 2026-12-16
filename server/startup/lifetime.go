package startup

import (
	"sync"

	"github.com/Autumn-27/artex/internal/lifecycle"
)

// Resources owns registrations and tracks users of a single application.
type Resources struct {
	usersOnce sync.Once
	users     lifecycle.Group

	once        sync.Once
	mu          sync.Mutex
	closed      bool
	closeModels func()
	bindings    runtimeReleases
	resources   runtimeReleases
}

// userGroup also handles shutdown before or during initialization.
func (l *Resources) userGroup() lifecycle.Group {
	l.usersOnce.Do(func() { l.users = lifecycle.New() })
	return l.users
}

// Cancel prevents new bindings and signals all admitted users. Worker
// cleanup can still use bindings until the owner calls Close.
func (l *Resources) Cancel(cause error) {
	l.mu.Lock()
	l.closed = true
	l.mu.Unlock()
	l.userGroup().Cancel(cause)
}

// Close follows Cancel and worker shutdown. Never hold the registration lock
// while joining users or running their release callbacks.
func (l *Resources) Close() {
	l.once.Do(func() {
		l.userGroup().Wait()
		l.mu.Lock()
		closeModels, bindings, resources := l.closeModels, l.bindings, l.resources
		l.closeModels, l.bindings, l.resources = nil, nil, nil
		l.mu.Unlock()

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
