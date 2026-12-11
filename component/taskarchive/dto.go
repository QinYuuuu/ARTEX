package taskarchive

import (
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
)

func archiveDTO(item *db.TaskArchive) *dto.TaskArchive {
	if item == nil {
		return nil
	}
	return &dto.TaskArchive{
		ID:                      item.ID,
		TaskID:                  item.TaskID,
		State:                   item.State,
		Phase:                   item.Phase,
		Progress:                item.Progress,
		Error:                   item.Error,
		Warnings:                item.Warnings,
		FormatVersion:           item.FormatVersion,
		SHA256:                  item.SHA256,
		OriginalSize:            item.OriginalSize,
		CompressedSize:          item.CompressedSize,
		TaskName:                item.TaskName,
		TaskDescription:         item.TaskDescription,
		TaskGoal:                item.TaskGoal,
		OriginalStatus:          item.OriginalStatus,
		CategoryIDSnapshot:      item.CategoryIDSnapshot,
		CategoryNameSnapshot:    item.CategoryNameSnapshot,
		SourceTaskIDs:           item.SourceTaskIDs,
		RemainingTimeoutSeconds: item.RemainingTimeoutSeconds,
		DataCounts:              item.DataCounts,
		AggregateStats:          item.AggregateStats,
		ArchivedAt:              item.ArchivedAt,
		RequestedAt:             item.RequestedAt,
		CreatedAt:               item.CreatedAt,
		UpdatedAt:               item.UpdatedAt,
	}
}
