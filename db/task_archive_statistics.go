package db

import (
	"context"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
)

type TaskArchiveTokenStatistics struct {
	Totals   TaskArchiveTokenTotals
	Profiles []ProfileUsage
	Daily    []ProfileDayUsage
}

type TaskArchiveFindingStatistics struct {
	Counts  []TaskArchiveCount
	Summary FindingStats
}

type TaskArchiveTokenTotals = dto.TaskArchiveTokenTotals

type TaskArchiveCount struct {
	Name  string
	Count int64
}

func (d *taskArchiveStoreImpl) archiveTaskTokenStatistics(ctx context.Context, tx bun.Tx, taskID, expID int64) (TaskArchiveTokenStatistics, error) {
	var stats TaskArchiveTokenStatistics
	usage := func() *bun.SelectQuery {
		return tx.NewSelect().Table("llm_usage").
			Where("COALESCE(task_id, '') = ? OR exploration_id = ?", strconv.FormatInt(taskID, 10), expID)
	}
	totals := &stats.Totals
	if err := usage().ColumnExpr("count(*), COALESCE(sum(input_tokens),0), COALESCE(sum(output_tokens),0), COALESCE(sum(cache_read),0), COALESCE(sum(cache_write),0)").
		Scan(ctx, &totals.Calls, &totals.InputTokens, &totals.OutputTokens, &totals.CacheReadTokens, &totals.CacheWriteTokens); err != nil {
		return TaskArchiveTokenStatistics{}, err
	}
	if err := usage().ColumnExpr("COALESCE(profile_name,'') AS profile_name, count(*) AS calls, 1 AS tasks").
		ColumnExpr("COALESCE(sum(input_tokens),0) AS input_tokens, COALESCE(sum(output_tokens),0) AS output_tokens").
		ColumnExpr("COALESCE(sum(cache_read),0) AS cache_read_tokens, COALESCE(sum(cache_write),0) AS cache_write_tokens").
		Group("profile_name").OrderExpr("sum(input_tokens) + sum(output_tokens) DESC").Scan(ctx, &stats.Profiles); err != nil {
		return TaskArchiveTokenStatistics{}, err
	}
	err := usage().ColumnExpr("COALESCE(profile_name,'') AS profile_name, to_char(ts AT TIME ZONE 'UTC','YYYY-MM-DD') AS date").
		ColumnExpr("COALESCE(sum(input_tokens),0) AS input_tokens, COALESCE(sum(output_tokens),0) AS output_tokens, COALESCE(sum(cache_read),0) AS cache_read_tokens").
		Group("profile_name", "date").Order("date").Scan(ctx, &stats.Daily)
	return stats, err
}

func (d *taskArchiveStoreImpl) archiveTaskSkillStatistics(ctx context.Context, tx bun.Tx, taskID, expID int64, found bool) ([]SkillStat, error) {
	tasks := 0
	if found {
		tasks = 1
	}
	rows, err := tx.NewSelect().Table("skill_usage").Column("skill").ColumnExpr("count(*) AS calls, ? AS tasks", tasks).
		ColumnExpr("COALESCE(array_agg(DISTINCT agent_key) FILTER (WHERE agent_key IS NOT NULL), ARRAY[]::text[]) AS agents").
		ColumnExpr("max(ts) AS last_used").Where("task_id = ? OR exploration_id = ?", taskID, expID).
		Where("found = ?", found).Group("skill").Rows(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	stats := []SkillStat{}
	for rows.Next() {
		var stat SkillStat
		if err := rows.Scan(&stat.Skill, &stat.Calls, &stat.Tasks, pgdialect.Array(&stat.Agents), &stat.LastUsed); err != nil {
			return nil, err
		}
		stats = append(stats, stat)
	}
	return stats, rows.Err()
}

func (d *taskArchiveStoreImpl) archiveTaskToolCounts(ctx context.Context, tx bun.Tx, taskID, expID int64) ([]TaskArchiveCount, error) {
	var counts []TaskArchiveCount
	err := tx.NewSelect().Table("tool_usage").ColumnExpr("tool_key AS name, count(*) AS count").
		Where("task_id = ? OR exploration_id = ?", taskID, expID).Group("tool_key").Scan(ctx, &counts)
	return counts, err
}

func (d *taskArchiveStoreImpl) archiveTaskFindingStatistics(ctx context.Context, tx bun.Tx, taskID, expID int64) (TaskArchiveFindingStatistics, error) {
	var stats TaskArchiveFindingStatistics
	if err := tx.NewSelect().Table("findings").
		ColumnExpr("COALESCE(NULLIF(severity,''),'unknown') AS name, count(*) AS count").
		Where("task_id = ?", taskID).Group("severity").Scan(ctx, &stats.Counts); err != nil {
		return TaskArchiveFindingStatistics{}, err
	}
	totals := &stats.Summary
	err := tx.NewSelect().Table("findings").Where("task_id = ?", taskID).
		ColumnExpr(`count(*), count(*) FILTER (WHERE status='pending'),
 count(*) FILTER (WHERE severity='critical'), count(*) FILTER (WHERE severity='high'),
 count(*) FILTER (WHERE severity='medium'), count(*) FILTER (WHERE severity='low'),
 COALESCE(array_agg(DISTINCT vulnclass) FILTER (WHERE vulnclass<>''), ARRAY[]::text[])`).
		Scan(ctx, &totals.Total, &totals.Pending, &totals.Critical, &totals.High, &totals.Medium, &totals.Low, pgdialect.Array(&totals.VulnClasses))
	return stats, err
}
