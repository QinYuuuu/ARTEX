package cron

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSnapshotShutdownWaitsForFinalFlush(t *testing.T) {
	var jobs Manager
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	flushing, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	done := jobs.StartSideSnapshots(ctx, func() {
		calls.Add(1)
		close(flushing)
		<-release
	})
	await(t, flushing)
	stopped := make(chan struct{})
	go func() { jobs.Stop(); close(stopped) }()
	select {
	case <-done:
		t.Fatal("snapshot completion preceded the final flush")
	default:
	}
	select {
	case <-stopped:
		t.Fatal("Stop did not wait for the final flush")
	default:
	}
	close(release)
	await(t, done)
	await(t, stopped)
	await(t, jobs.StartSideSnapshots(t.Context(), func() { t.Error("restarted snapshots after Stop") }))
	require.EqualValues(t, 1, calls.Load())
}

type proxyFixture struct {
	entered, stopping, release chan struct{}
}

func (p *proxyFixture) ProxyAddr() string { return "fixture" }
func (p *proxyFixture) Start() error {
	close(p.entered)
	<-p.stopping
	<-p.release
	return nil
}
func (p *proxyFixture) StopProxy() error { close(p.stopping); return nil }

func TestProxyShutdownJoinsListener(t *testing.T) {
	var jobs Manager
	proxy := &proxyFixture{make(chan struct{}), make(chan struct{}), make(chan struct{})}
	require.True(t, jobs.StartTrafficProxy(t.Context(), "fixture", proxy))
	await(t, proxy.entered)
	require.False(t, jobs.StartTrafficProxy(t.Context(), "duplicate", proxy))
	done := make(chan struct{})
	go func() { jobs.Stop(); close(done) }()
	await(t, proxy.stopping)
	select {
	case <-done:
		t.Fatal("Stop returned before listener cleanup completed")
	default:
	}
	close(proxy.release)
	await(t, done)
}
