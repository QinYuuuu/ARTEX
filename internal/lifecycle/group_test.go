package lifecycle

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
)

func TestNewCreatesIndependentGroups(t *testing.T) {
	first, second := New(), New()
	first.Cancel(context.Canceled)
	first.Wait()
	if _, _, ok := first.Begin(t.Context()); ok {
		t.Fatal("stopped group accepted new work")
	}
	ctx, finish, ok := second.Begin(t.Context())
	if !ok || ctx.Err() != nil {
		t.Fatal("stopping one group affected another")
	}
	finish()
	second.Wait()
}

func TestCancelWaitsForCleanupAndRejectsNewWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		group := New()
		ctx, finish, ok := group.Begin(context.Background())
		if !ok {
			t.Fatal("work rejected before shutdown")
		}
		cause := errors.New("application stopping")
		group.Cancel(cause)
		group.Cancel(errors.New("second shutdown"))
		if !errors.Is(context.Cause(ctx), cause) {
			t.Fatalf("first cancellation cause lost: %v", context.Cause(ctx))
		}
		if _, _, ok := group.Begin(context.Background()); ok {
			t.Fatal("accepted work after cancellation")
		}
		var waited bool
		go func() {
			group.Wait()
			waited = true
		}()
		synctest.Wait()
		if waited {
			t.Fatal("cancellation was mistaken for cleanup completion")
		}
		finish()
		finish()
		synctest.Wait()
		if !waited {
			t.Fatal("cleanup did not unblock Wait")
		}
	})
}

func TestWaitSealsAdmissionAndJoinsEveryUser(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		group := New()
		first, finishFirst, ok := group.Begin(t.Context())
		if !ok {
			t.Fatal("first user rejected")
		}
		second, finishSecond, ok := group.Begin(t.Context())
		if !ok {
			t.Fatal("second user rejected")
		}
		var waited bool
		go func() {
			group.Wait()
			waited = true
		}()
		synctest.Wait()
		if _, _, ok := group.Begin(t.Context()); ok {
			t.Fatal("Wait accepted a late user")
		}
		if first.Err() != nil || second.Err() != nil {
			t.Fatal("Wait canceled an accepted user")
		}

		finishFirst()
		finishFirst()
		synctest.Wait()
		if waited {
			t.Fatal("Wait returned while the second user was still cleaning up")
		}
		finishSecond()
		synctest.Wait()
		if !waited {
			t.Fatal("Wait did not return after the last user finished")
		}
	})
}

func TestSealPreservesAcceptedContextAndParentCause(t *testing.T) {
	group := New()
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
	synctest.Test(t, func(t *testing.T) {
		cause := errors.New("application stopping")
		for round := range 30 {
			group := New()
			var callers sync.WaitGroup
			start := make(chan struct{})
			const workers = 30
			admitted := make(chan struct{}, workers)
			for range workers {
				callers.Go(func() {
					<-start
					ctx, finish, ok := group.Begin(t.Context())
					if !ok {
						return
					}
					defer finish()
					admitted <- struct{}{}
					<-ctx.Done()
					if !errors.Is(context.Cause(ctx), cause) {
						t.Errorf("round %d: unexpected cause: %v", round, context.Cause(ctx))
					}
				})
			}
			close(start)
			// Race shutdown with the remaining callers only after one has entered.
			<-admitted
			group.Cancel(cause)
			group.Wait()
			callers.Wait()
		}
	})
}
