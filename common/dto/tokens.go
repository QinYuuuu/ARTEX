package dto

// DailyTokenBucket is a UTC day's completed task token consumption.
type DailyTokenBucket struct {
	Day             string `json:"day"`
	InputTokens     int    `json:"input_tokens"`
	OutputTokens    int    `json:"output_tokens"`
	CacheReadTokens int    `json:"cache_read_tokens"`
}

// ConvTokenSummary includes conversations with no completed run.
type ConvTokenSummary struct {
	LLMProfileID     *int64 `json:"llm_profile_id"`
	CreatedAt        string `json:"created_at"`
	InputTokens      int    `json:"input_tokens"`
	OutputTokens     int    `json:"output_tokens"`
	CacheReadTokens  int    `json:"cache_read_tokens"`
	CacheWriteTokens int    `json:"cache_write_tokens"`
}

type UsageReport struct {
	ByProfile []ProfileUsage    `json:"by_profile"`
	Daily     []ProfileDayUsage `json:"daily"`
}
