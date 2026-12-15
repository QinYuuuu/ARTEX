package httpbase

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// delayedListener keeps Serve in Accept while Shutdown closes its listeners.
type delayedListener struct {
	release chan struct{}
	closes  int
}

func (l *delayedListener) Addr() net.Addr { return &net.TCPAddr{} }

func (l *delayedListener) Accept() (net.Conn, error) {
	<-l.release
	return nil, net.ErrClosed
}

func (l *delayedListener) Close() error {
	l.closes++
	if l.closes > 1 {
		return net.ErrClosed
	}
	return nil
}

func TestGracefulServerClosesListenerOnceWhileAcceptReturns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &delayedListener{release: make(chan struct{})}
		ctx, stop := context.WithCancel(t.Context())
		s := NewGracefulServer(GraceServerOpt{}, nil)
		done := make(chan error, 1)
		go func() { done <- s.serve(ctx, l) }()
		synctest.Wait() // Serve has registered the listener and entered Accept.
		stop()
		synctest.Wait() // Shutdown is waiting for Serve to exit.
		close(l.release)
		if err := <-done; err != nil {
			t.Errorf("normal shutdown returned %v", err)
		}
		if l.closes != 1 {
			t.Errorf("listener closed %d times, want 1", l.closes)
		}
	})
}

type shutdownListener struct {
	net.Listener
	closed chan struct{}
	once   sync.Once
}

func (l *shutdownListener) Close() error {
	err := l.Listener.Close()
	l.once.Do(func() { close(l.closed) })
	return err
}

func TestGracefulServerStopsAdmissionBeforeNotificationAndWaitsForStream(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l := &shutdownListener{Listener: listener, closed: make(chan struct{})}
	t.Cleanup(func() { _ = l.Close() })
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	appCtx, cancelApp := context.WithCancel(t.Context())
	defer cancelApp()
	started, cleaning, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	s := NewGracefulServer(GraceServerOpt{}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("streaming ResponseWriter capability lost")
		} else {
			_, _ = io.WriteString(w, "ready\n")
			flusher.Flush()
		}
		close(started)
		<-appCtx.Done()
		close(cleaning)
		<-release
	}))
	s.RegisterOnShutdown(func() {
		select {
		case <-l.closed:
		default:
			t.Error("application canceled before listener closed")
		}
		cancelApp()
	})
	done := make(chan error, 1)
	go func() { done <- s.serve(ctx, l) }()
	clientDone := make(chan struct{})
	go func() {
		defer close(clientDone)
		resp, err := http.Get("http://" + l.Addr().String())
		if err != nil {
			t.Error(err)
			return
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
	}()
	awaitShutdownEvent(t, started)
	stop()
	awaitShutdownEvent(t, cleaning)
	recorder := httptest.NewRecorder()
	s.server.Handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("request admitted after shutdown: %d", recorder.Code)
	}
	select {
	case err := <-done:
		t.Fatalf("returned before handler cleanup: %v", err)
	default:
	}
	unblock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("HTTP shutdown did not finish")
	}
	awaitShutdownEvent(t, clientDone)
}

func TestGracefulServerTimeoutStillJoinsHandlerCleanup(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	started, cleaning, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	s := NewGracefulServer(GraceServerOpt{ShutdownTimeout: 20 * time.Millisecond}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		close(cleaning)
		<-release
	}))
	done := make(chan error, 1)
	go func() { done <- s.serve(ctx, l) }()
	clientDone := make(chan struct{})
	go func() {
		defer close(clientDone)
		resp, err := http.Get("http://" + l.Addr().String())
		if err == nil {
			resp.Body.Close()
		}
	}()
	awaitShutdownEvent(t, started)
	stop()
	awaitShutdownEvent(t, cleaning)
	select {
	case err := <-done:
		t.Fatalf("timeout skipped handler cleanup: %v", err)
	default:
	}
	unblock()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("shutdown error = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("handler cleanup did not unblock shutdown")
	}
	awaitShutdownEvent(t, clientDone)
}

func awaitShutdownEvent(t *testing.T, event <-chan struct{}) {
	t.Helper()
	select {
	case <-event:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for lifecycle event")
	}
}

func TestGracefulServerReturnsListenErrorForOccupiedAddress(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	srv := NewGracefulServer(GraceServerOpt{Addr: listener.Addr().String()}, http.NotFoundHandler())
	if err := srv.Run(t.Context()); err == nil {
		t.Fatal("expected a listen error for an occupied address")
	}
}
