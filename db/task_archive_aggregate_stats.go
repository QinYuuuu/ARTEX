package db

import (
	"context"
	"encoding/json"
)

// TaskArchiveAggregate is the compact, non-sensitive statistics section of a
// cold archive manifest. Fields are additive so older archive formats remain
// readable when new dashboard dimensions are introduced.
type TaskArchiveAggregate struct {
	TokenProfiles     []ProfileUsage    `json:"token_profiles"`
	TokenDaily        []ProfileDayUsage `json:"token_daily"`
	Skills            map[string]int    `json:"skills"`
	SkillStats        []SkillStat       `json:"skill_stats"`
	MissingSkillStats []SkillStat       `json:"missing_skill_stats"`
	Tools             map[string]int    `json:"tools"`
	FindingStats      FindingStats      `json:"finding_stats"`
}

// ArchivedTaskAggregates reads persisted summaries for tasks currently archived.
// Combining them with live ledger statistics belongs to the statistics component.
func (d *taskArchiveStoreImpl) ArchivedTaskAggregates() ([]TaskArchiveAggregate, error) {
	if err := d.initialized(); err != nil {
		return nil, err
	}
	rows, err := d.db.Core.NewSelect().TableExpr("task_archives AS archive").Column("archive.aggregate_stats").
		Join("JOIN tasks AS task ON task.id = archive.task_id").Where("task.archived_at IS NOT NULL").Rows(context.Background())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TaskArchiveAggregate{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var item TaskArchiveAggregate
		if err := json.Unmarshal(raw, &item); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}
