package task

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/norma/harness"
	"github.com/stretchr/testify/require"
)

func TestWorkerLLMRetryPolicy(t *testing.T) {
	workers := &workers{}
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

func TestWorkerDoesNotReplayHandledModelFailure(t *testing.T) {
	cause := errors.New("model error")
	require.True(t, retryableWorkerModelError(harness.ReasonModelError, cause))
	for _, exhausted := range []bool{true, false} {
		err := fmt.Errorf("worker: %w", &apperrors.TaskLLMError{TaskID: "7", ChainExhausted: exhausted, Cause: cause})
		require.False(t, retryableWorkerModelError(harness.ReasonModelError, err))
		require.Equal(t, exhausted, apperrors.IsTaskChainExhausted(err))
		require.ErrorIs(t, err, cause)
	}
}
