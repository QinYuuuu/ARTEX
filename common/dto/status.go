package dto

type Health struct {
	OK      bool   `json:"ok"`
	Service string `json:"service"`
	Version string `json:"version"`
}

// StatusStats preserves absent global sources and a present-but-null exploration
// result when its best-effort query fails.
type StatusStats struct {
	EngineMode     string          `json:"engine_mode"`
	LLMConfigured  bool            `json:"llm_configured"`
	Traffic        *int            `json:"traffic,omitempty"`
	TrafficEnabled bool            `json:"traffic_enabled,omitempty"`
	Assets         *int            `json:"assets,omitempty"`
	AssetCounts    *map[string]int `json:"asset_counts,omitempty"`
	Exploration    *map[string]int `json:"exploration,omitempty"`
	ActiveTask     *StatusTask     `json:"active_task,omitempty"`
}

type StatusTask struct {
	ID           string `json:"id"`
	Description  string `json:"description"`
	Goal         string `json:"goal"`
	Running      bool   `json:"running"`
	Paused       bool   `json:"paused"`
	EngineMode   string `json:"engine_mode"`
	InFlight     int    `json:"in_flight"`
	LLMInFlight  int64  `json:"llm_in_flight"`
	LastActivity int64  `json:"last_activity"`
	Stalled      bool   `json:"stalled"`
	GoalsTotal   int    `json:"goals_total"`
	GoalsMet     int    `json:"goals_met"`
}
