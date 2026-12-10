package llm

import (
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
)

func retryOverrideDTO(p db.RetryOverride) dto.RetryOverride {
	return dto.RetryOverride{Connect: dto.RetryRule(p.Connect), Empty: dto.RetryRule(p.Empty), Stream: dto.RetryRule(p.Stream)}
}
func retryOverrideRecord(p dto.RetryOverride) db.RetryOverride {
	return db.RetryOverride{Connect: db.RetryRule(p.Connect), Empty: db.RetryRule(p.Empty), Stream: db.RetryRule(p.Stream)}
}
func retryPolicyDTO(p db.LLMRetryPolicy) dto.LLMRetryPolicy {
	return dto.LLMRetryPolicy{Connect: dto.RetryRule(p.Connect), Empty: dto.RetryRule(p.Empty), Stream: dto.RetryRule(p.Stream), Breaker: dto.RetryRule(p.Breaker), Intent: dto.RetryRule(p.Intent)}
}
func retryPolicyRecord(p dto.LLMRetryPolicy) db.LLMRetryPolicy {
	return db.LLMRetryPolicy{Connect: db.RetryRule(p.Connect), Empty: db.RetryRule(p.Empty), Stream: db.RetryRule(p.Stream), Breaker: db.RetryRule(p.Breaker), Intent: db.RetryRule(p.Intent)}
}
