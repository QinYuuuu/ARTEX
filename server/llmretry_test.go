package server

import (
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/dto"
)

// -1 turns the same-provider layer off entirely (0 retries), rather than being
// mistaken for "unset".
func TestSameProviderRetryDisabled(t *testing.T) {
	retries, _ := sameProviderRetryPolicy(dto.ModelRetryConfig{StreamAttempts: -1})
	if retries != 0 {
		t.Fatalf("retries=%d, want 0 (disabled)", retries)
	}
}

func TestSameProviderRetryDefaultsAndInterval(t *testing.T) {
	n, backoff := sameProviderRetryPolicy(dto.ModelRetryConfig{})
	if n != sameProviderStreamRetries || backoff(1) != time.Second {
		t.Fatal("changed default retry policy")
	}
	n, backoff = sameProviderRetryPolicy(dto.ModelRetryConfig{StreamAttempts: 4, StreamInterval: 1500 * time.Millisecond})
	if n != 4 || backoff(0) != 1500*time.Millisecond || backoff(3) != 1500*time.Millisecond {
		t.Fatal("changed explicit retry policy")
	}
}
