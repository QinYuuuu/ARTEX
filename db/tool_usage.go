package db

import "context"

// ToolUsage is one catalog tool invocation. It stores attribution dimensions only:
// tool arguments and results are deliberately excluded from the ledger.
type ToolUsage struct {
	ToolKey       string `json:"tool_key"`
	AgentKey      string `json:"agent_key"`
	TaskID        int64  `json:"task_id"`
	ExplorationID int64  `json:"exploration_id"`
	IntentID      int64  `json:"intent_id"`
	SessionID     string `json:"session_id"`
}

// InsertToolUsage appends one ledger row. Runtime callers treat metering as
// best-effort so a statistics failure never interrupts the tool itself.
func (s *usageStore) InsertToolUsage(u *ToolUsage) error {
	values := map[string]any{
		"tool_key":       u.ToolKey,
		"agent_key":      nullIfEmpty(u.AgentKey),
		"session_id":     nullIfEmpty(u.SessionID),
		"task_id":        nullIfZero(u.TaskID),
		"exploration_id": nullIfZero(u.ExplorationID),
		"intent_id":      nullIfZero(u.IntentID),
	}
	_, err := s.db.Core.NewInsert().Model(&values).Table("tool_usage").Exec(context.Background())
	return err
}

// ToolUsageCounts returns invocation totals keyed by catalog tool key. Entries
// without calls are absent; API callers merge the result into the tools catalog.
func (d *statisticsStoreImpl) ToolUsageCounts() (map[string]int, error) {
	if err := d.initialized(); err != nil {
		return nil, err
	}
	rows, err := d.db.Query(`
SELECT tool_key, COUNT(*)
FROM tool_usage
GROUP BY tool_key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var key string
		var calls int
		if err := rows.Scan(&key, &calls); err != nil {
			return nil, err
		}
		out[key] = calls
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
