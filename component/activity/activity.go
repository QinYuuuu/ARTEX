// Package activity persists execution events and maps them to API responses.
package activity

import (
	"strconv"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
)

func FromRecord(a db.Activity) dto.Activity {
	return FromEvent(dto.ActivityEvent(a))
}

func FromEvent(a dto.ActivityEvent) dto.Activity {
	d := dto.Activity{
		Seq:              a.ID,
		Worker:           a.Worker,
		TS:               a.CreatedAt.Format(time.RFC3339),
		Kind:             a.Kind,
		Tool:             a.Tool,
		ToolUseID:        a.ToolUseID,
		IsError:          a.IsError,
		Summary:          a.Summary,
		Detail:           a.Detail,
		Metadata:         a.Metadata,
		InputTokens:      a.InputTokens,
		OutputTokens:     a.OutputTokens,
		CacheReadTokens:  a.CacheReadTokens,
		CacheWriteTokens: a.CacheWriteTokens,
		MainSeg:          a.MainSeg,
		Inherited:        a.Inherited,
	}
	if a.NodeID != nil {
		d.IntentID = strconv.FormatInt(*a.NodeID, 10)
	}
	if a.SourceTaskID > 0 {
		d.SourceTaskID = strconv.FormatInt(a.SourceTaskID, 10)
	}
	return d
}

// FromRecords preserves the response contract that an empty list encodes as [].
func FromRecords(rows []db.Activity) []dto.Activity {
	items := make([]dto.Activity, len(rows))
	for i, row := range rows {
		items[i] = FromRecord(row)
	}
	return items
}
