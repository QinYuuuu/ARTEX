package taskloop

import (
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/require"
)

func TestWorkerLLMRetryPolicy(t *testing.T) {
	workers := &Workers{}
	retries, backoff := workers.modelErrorRetryPolicy()
	require.Equal(t, modelErrorRetries, retries)
	require.Equal(t, modelErrorRetryBackoff, backoff)
	require.Equal(t, defaultEmptyTurnNudges, workers.emptyTurnNudgeLimit())

	workers.RetryRules = func() (dto.RetryRule, dto.RetryRule) {
		return dto.RetryRule{Attempts: 4, IntervalMS: 250}, dto.RetryRule{Attempts: -1}
	}
	retries, backoff = workers.modelErrorRetryPolicy()
	require.Equal(t, 4, retries)
	require.Equal(t, 250*time.Millisecond, backoff)
	require.Zero(t, workers.emptyTurnNudgeLimit())
}
