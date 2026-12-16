// Package lifecycle tracks resource users through cancellation and cleanup.
package lifecycle

import (
	"context"
	"sync"
)

// Group tracks work owned by one application or subsystem. A stopped group
// cannot be restarted.
type Group interface {
	// Begin reserves work before launch. Call finish after all cleanup.
	// It is safe to call finish more than once.
	Begin(parent context.Context) (ctx context.Context, finish func(), ok bool)
	// Seal rejects new work without interrupting accepted users.
	Seal()
	// Cancel seals admission and signals accepted users without waiting.
	Cancel(cause error)
	// Wait seals admission and waits for all users to finish cleanup.
	Wait()
}

// New creates an independent group that accepts work immediately.
func New() Group { return &group{} }

type group struct {
	mu       sync.Mutex
	sealed   bool
	canceled bool
	users    map[*user]context.CancelCauseFunc
	wg       sync.WaitGroup
}

type user struct{ marker byte }

func (g *group) Begin(parent context.Context) (ctx context.Context, finish func(), ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.sealed {
		return nil, nil, false
	}
	ctx, cancel := context.WithCancelCause(parent)
	u := &user{}
	if g.users == nil {
		g.users = make(map[*user]context.CancelCauseFunc)
	}
	g.users[u] = cancel
	g.wg.Add(1)
	var once sync.Once
	return ctx, func() {
		once.Do(func() {
			cancel(nil)
			g.mu.Lock()
			delete(g.users, u)
			g.mu.Unlock()
			g.wg.Done()
		})
	}, true
}

func (g *group) Seal() {
	g.mu.Lock()
	g.sealed = true
	g.mu.Unlock()
}

// Cancel seals admission and signals every accepted user. It does not wait for
// them to exit and never calls cancellation functions while holding the lock.
func (g *group) Cancel(cause error) {
	g.mu.Lock()
	g.sealed = true
	if g.canceled {
		g.mu.Unlock()
		return
	}
	g.canceled = true
	cancels := make([]context.CancelCauseFunc, 0, len(g.users))
	for _, cancel := range g.users {
		cancels = append(cancels, cancel)
	}
	g.mu.Unlock()
	for _, cancel := range cancels {
		cancel(cause)
	}
}

// Wait seals admission and joins accepted users, including their final writes.
// Call Cancel first when those users require cancellation to exit.
func (g *group) Wait() {
	g.Seal()
	g.wg.Wait()
}
