package chat

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/config"
	"github.com/stretchr/testify/require"
)

func testBindings(marker string) Bindings {
	return Bindings{
		PrepareTask: func(context.Context, string) (string, error) { return marker, nil },
		SendMessage: func(context.Context, string, dto.ChatInput) (dto.ChatResult, error) { return dto.ChatResult{}, nil },
		TaskStatus:  func(context.Context, string) (bool, error) { return false, nil },
		StopTask:    func(context.Context, string) (string, error) { return "idle", nil },
		BeginUpload: func(context.Context, string, string) (dto.ChatUploadTarget, error) {
			return dto.ChatUploadTarget{}, nil
		},
		SaveFile: func(context.Context, dto.ChatUploadTarget, dto.ChatUploadFile) (dto.ChatAttachment, error) {
			return dto.ChatAttachment{}, nil
		},
		ReleaseUpload: func(context.Context, dto.ChatUploadTarget) {},
	}
}

func TestChatRuntimeIsolationAndRelease(t *testing.T) {
	first := &config.Config{RuntimeID: t.Name() + "/one"}
	second := &config.Config{RuntimeID: t.Name() + "/two"}
	release, err := Register(first, testBindings("one"))
	require.NoError(t, err)
	t.Cleanup(release)
	releaseSecond, err := Register(second, testBindings("two"))
	require.NoError(t, err)
	t.Cleanup(releaseSecond)
	for cfg, expected := range map[*config.Config]string{first: "one", second: "two"} {
		copy := *cfg
		chat, err := Get(&copy)
		require.NoError(t, err)
		value, err := chat.Prepare(t.Context(), "active")
		require.NoError(t, err)
		require.Equal(t, expected, value)
	}
	_, err = Register(first, testBindings("replacement"))
	require.ErrorContains(t, err, "already registered")
	release()
	_, err = Get(first)
	require.ErrorContains(t, err, "not initialized")
	_, err = Get(second)
	require.NoError(t, err)
	releaseNew, err := Register(first, testBindings("new"))
	require.NoError(t, err)
	t.Cleanup(releaseNew)
	release()
	chat, err := Get(first)
	require.NoError(t, err)
	value, err := chat.Prepare(t.Context(), "active")
	require.NoError(t, err)
	require.Equal(t, "new", value)
}

func TestChatRuntimeConcurrentRegistration(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	var winners atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			release, err := Register(cfg, testBindings("one"))
			if err == nil {
				winners.Add(1)
				t.Cleanup(release)
			}
		})
	}
	wg.Wait()
	require.EqualValues(t, 1, winners.Load())
}

func TestChatRuntimeRequiresCompleteBindings(t *testing.T) {
	for _, cfg := range []*config.Config{nil, {}} {
		_, err := Get(cfg)
		require.Error(t, err)
		_, err = Register(cfg, testBindings("one"))
		require.Error(t, err)
	}
	cfg := &config.Config{RuntimeID: t.Name()}
	_, err := Register(cfg, Bindings{})
	require.ErrorContains(t, err, "incomplete")
	_, err = Get(cfg)
	require.ErrorContains(t, err, "not initialized")
	release, err := Register(cfg, testBindings("retry"))
	require.NoError(t, err)
	t.Cleanup(release)
}
