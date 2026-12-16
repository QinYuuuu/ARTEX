package httpbase

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/Autumn-27/artex/internal/lifecycle"
)

// GracefulServer owns HTTP admission and request cleanup. The application owns
// signals, background work and shared resources, and may release those resources
// only after Run returns.
type GracefulServer struct {
	server          *http.Server
	shutdownTimeout time.Duration
	requests        lifecycle.Group
	onShutdown      []func()
}

type GraceServerOpt struct {
	Addr              string
	ReadHeaderTimeout time.Duration
	ShutdownTimeout   time.Duration
}

func NewGracefulServer(opt GraceServerOpt, handler http.Handler) *GracefulServer {
	if opt.ReadHeaderTimeout <= 0 {
		opt.ReadHeaderTimeout = 10 * time.Second
	}
	if opt.ShutdownTimeout <= 0 {
		opt.ShutdownTimeout = 5 * time.Second
	}
	if handler == nil {
		handler = http.DefaultServeMux
	}
	s := &GracefulServer{shutdownTimeout: opt.ShutdownTimeout, requests: lifecycle.New()}
	s.server = &http.Server{
		Addr: opt.Addr, ReadHeaderTimeout: opt.ReadHeaderTimeout,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, finish, ok := s.requests.Begin(r.Context())
			if !ok {
				http.Error(w, "server shutting down", http.StatusServiceUnavailable)
				return
			}
			defer finish()
			handler.ServeHTTP(w, r.WithContext(ctx))
		}),
	}
	return s
}

// RegisterOnShutdown registers a cancellation notification, before Run is called.
// Notifications run in registration order after admission stops and before HTTP
// draining. They must not wait for handlers or close resources handlers use.
// Unlike http.Server.RegisterOnShutdown, these notifications finish before Run
// returns; final resource cleanup belongs to the application's exit sequence.
func (s *GracefulServer) RegisterOnShutdown(notify func()) {
	s.onShutdown = append(s.onShutdown, notify)
}

// Run serves until ctx is canceled or the listener fails. It is called once per
// instance and returns startup/serve errors instead of exiting the process.
func (s *GracefulServer) Run(ctx context.Context) error {
	listener, err := net.Listen("tcp", s.server.Addr)
	if err != nil {
		return fmt.Errorf("listen HTTP: %w", err)
	}
	return s.serve(ctx, listener)
}

// The early close before notifications and net/http's own close must share
// the same result, even when Serve has yet to return from Accept.
type onceCloseListener struct {
	net.Listener
	closeOnce func() error
}

func (l *onceCloseListener) Close() error { return l.closeOnce() }

func (s *GracefulServer) serve(ctx context.Context, listener net.Listener) error {
	listener = &onceCloseListener{Listener: listener, closeOnce: sync.OnceValue(listener.Close)}
	served := make(chan error, 1)
	go func() { served <- s.server.Serve(listener) }()
	var serveErr error
	serveReturned := false
	select {
	case <-ctx.Done():
	case serveErr = <-served:
		serveReturned = true
		if errors.Is(serveErr, http.ErrServerClosed) {
			serveErr = nil
		}
	}

	s.requests.Seal()
	_ = listener.Close()
	s.server.SetKeepAlivesEnabled(false)
	for _, notify := range s.onShutdown {
		notify()
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), s.shutdownTimeout)
	defer cancel()
	shutdownErr := s.server.Shutdown(shutdownCtx)
	if shutdownErr != nil {
		// Closing connections alone does not join handlers. Cancel their request
		// contexts and wait for their cleanup before allowing store closure.
		s.requests.Cancel(shutdownErr)
		_ = s.server.Close()
	}
	s.requests.Wait()
	if !serveReturned {
		<-served
	}
	return errors.Join(serveErr, shutdownErr)
}
