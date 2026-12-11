package lifecycle

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestCancelWaitsForCleanupAndRejectsNewWork(t *testing.T) {
	var group Group
	ctx, finish, ok := group.Begin(context.Background())
	if !ok {
		t.Fatal("work rejected before shutdown")
	}
	cause := errors.New("application stopping")
	group.Cancel(cause)
	if !errors.Is(context.Cause(ctx), cause) {
		t.Fatalf("cause = %v", context.Cause(ctx))
	}
	if _, _, ok := group.Begin(context.Background()); ok {
		t.Fatal("accepted work after cancellation")
	}
	waited := make(chan struct{})
	go func() { group.Wait(); close(waited) }()
	select {
	case <-waited:
		t.Fatal("cancellation was mistaken for cleanup completion")
	default:
	}
	finish()
	finish()
	select {
	case <-waited:
	case <-time.After(time.Second):
		t.Fatal("cleanup did not unblock Wait")
	}
}

func TestSealPreservesAcceptedContextAndParentCause(t *testing.T) {
	var group Group
	parent, cancel := context.WithCancelCause(context.Background())
	ctx, finish, ok := group.Begin(parent)
	if !ok {
		t.Fatal("work rejected")
	}
	defer finish()
	group.Seal()
	if ctx.Err() != nil {
		t.Fatal("stopping admission canceled an accepted request")
	}
	if _, _, ok := group.Begin(parent); ok {
		t.Fatal("accepted work after Seal")
	}
	cause := errors.New("parent stopped")
	cancel(cause)
	group.Cancel(errors.New("later shutdown"))
	if !errors.Is(context.Cause(ctx), cause) {
		t.Fatalf("parent cause lost: %v", context.Cause(ctx))
	}
}

func TestConcurrentAdmissionAndShutdown(t *testing.T) {
	for round := 0; round < 30; round++ {
		var group Group
		var callers sync.WaitGroup
		start := make(chan struct{})
		for i := 0; i < 30; i++ {
			callers.Add(1)
			go func() {
				defer callers.Done()
				<-start
				ctx, finish, ok := group.Begin(context.Background())
				if ok {
					<-ctx.Done()
					finish()
				}
			}()
		}
		close(start)
		group.Cancel(context.Canceled)
		group.Wait()
		callers.Wait()
	}
}
