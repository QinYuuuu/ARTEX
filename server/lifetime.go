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

	once             sync.Once
	mu               sync.Mutex
	closed           bool
	closeModels      func()
	releases         []func()
	releaseResources func()
}

// Shutdown seals registration before cancellation. Workers can take the
// registration lock during cleanup, so never hold it while joining them.
func (l *Lifetime) Shutdown(cause error) {
	l.once.Do(func() {
		l.mu.Lock()
		l.closed = true
		closeModels, releases, releaseResources := l.closeModels, l.releases, l.releaseResources
		l.closeModels, l.releases, l.releaseResources = nil, nil, nil
		l.mu.Unlock()

		l.users.Cancel(cause)
		l.cron.Stop()
		l.users.Wait()
		if closeModels != nil {
			closeModels()
		}
		for _, release := range releases {
			release()
		}
		if releaseResources != nil {
			releaseResources()
		}
	})
}
