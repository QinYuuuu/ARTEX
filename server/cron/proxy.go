package cron

import (
	"context"
	"log/slog"
)

type recordingProxy interface {
	Start() error
	StopProxy() error
	ProxyAddr() string
}

// StartTrafficProxy owns the listener lifetime. Storage remains open until the
// application's resource owner closes it after Stop has joined this worker.
func (g *Manager) StartTrafficProxy(ctx context.Context, address string, proxy recordingProxy) bool {
	return g.Start(ctx, "traffic-proxy", func(ctx context.Context) func() {
		done := make(chan struct{})
		go func() {
			defer close(done)
			if ctx.Err() != nil {
				return
			}
			slog.Info("start recording proxy", "address", address, "proxy", proxy.ProxyAddr())
			if err := proxy.Start(); err != nil && ctx.Err() == nil {
				slog.Warn("recording proxy stopped", "error", err)
			}
		}()
		return func() {
			if err := proxy.StopProxy(); err != nil {
				slog.Warn("stop recording proxy", "error", err)
			}
			<-done
		}
	})
}
