package activity

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestFromRecord(t *testing.T) {
	created := time.Date(2026, 8, 19, 12, 0, 0, 123, time.FixedZone("UTC+8", 8*3600))
	intent := int64(44)
	seg, input, output, read, write := 0, 1, 2, 3, 4
	metadata := json.RawMessage(`{"key":"value"}`)
	got := FromRecord(db.Activity{
		ID: 45, NodeID: &intent, CreatedAt: created, SourceTaskID: 7, Inherited: true,
		Worker: "worker", Kind: "result", Tool: "tool", ToolUseID: "call", IsError: true,
		Summary: "summary", Detail: "detail", Metadata: metadata, MainSeg: &seg,
		InputTokens: &input, OutputTokens: &output, CacheReadTokens: &read, CacheWriteTokens: &write,
	})
	require.Equal(t, dto.Activity{
		Seq: 45, IntentID: "44", TS: "2026-08-19T12:00:00+08:00", SourceTaskID: "7", Inherited: true,
		Worker: "worker", Kind: "result", Tool: "tool", ToolUseID: "call", IsError: true,
		Summary: "summary", Detail: "detail", Metadata: metadata, MainSeg: &seg,
		InputTokens: &input, OutputTokens: &output, CacheReadTokens: &read, CacheWriteTokens: &write,
	}, got)
}

func TestFromRecordOmitsAbsentFields(t *testing.T) {
	got := FromRecord(db.Activity{ID: 1, SourceTaskID: -1})
	require.Equal(t, dto.Activity{Seq: 1, TS: "0001-01-01T00:00:00Z"}, got)
}

func TestFromRecordsPreservesEmptyListAndOrder(t *testing.T) {
	require.Equal(t, []dto.Activity{}, FromRecords(nil))
	rows := []db.Activity{{ID: 2}, {ID: 1}}
	require.Equal(t, []dto.Activity{FromRecord(rows[0]), FromRecord(rows[1])}, FromRecords(rows))
}
