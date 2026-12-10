package dto

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTaskArchiveFormatCompatibility(t *testing.T) {
	for _, version := range []int{TaskArchiveLegacyFormatVersion, TaskArchiveFormatVersion} {
		if !IsTaskArchiveFormatSupported(version) {
			t.Fatalf("archive format %d should be supported", version)
		}
	}
	for _, version := range []int{0, TaskArchiveFormatVersion + 1} {
		if IsTaskArchiveFormatSupported(version) {
			t.Fatalf("archive format %d should be rejected", version)
		}
	}
}

func TestTaskArchiveSnapshotValidateFormat(t *testing.T) {
	llmRecordsPath := TaskArchiveLLMRecordsPath
	wrongPath, emptyPath := "other.ndjson", ""
	for _, tc := range []struct {
		name     string
		snapshot *TaskArchiveSnapshot
		valid    bool
	}{
		{"nil", nil, false},
		{"legacy inline", &TaskArchiveSnapshot{FormatVersion: 1}, true},
		{"v2 inline", &TaskArchiveSnapshot{FormatVersion: 2}, true},
		{"current inline", &TaskArchiveSnapshot{FormatVersion: TaskArchiveFormatVersion}, true},
		{"v2 stream", &TaskArchiveSnapshot{FormatVersion: 2, StreamedTables: TaskArchiveStreamedTables{LLMRecords: &llmRecordsPath}}, true},
		{"current stream", &TaskArchiveSnapshot{FormatVersion: TaskArchiveFormatVersion, StreamedTables: TaskArchiveStreamedTables{LLMRecords: &llmRecordsPath}}, true},
		{"unknown version", &TaskArchiveSnapshot{FormatVersion: TaskArchiveFormatVersion + 1}, false},
		{"legacy stream", &TaskArchiveSnapshot{FormatVersion: 1, StreamedTables: TaskArchiveStreamedTables{LLMRecords: &llmRecordsPath}}, false},
		{"wrong path", &TaskArchiveSnapshot{FormatVersion: 3, StreamedTables: TaskArchiveStreamedTables{LLMRecords: &wrongPath}}, false},
		{"empty path", &TaskArchiveSnapshot{FormatVersion: 3, StreamedTables: TaskArchiveStreamedTables{LLMRecords: &emptyPath}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.snapshot.ValidateFormat()
			if tc.valid && err != nil {
				t.Fatal(err)
			}
			if !tc.valid && !errors.Is(err, ErrTaskArchiveFormatMismatch) {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

func TestTaskArchiveSnapshotLegacyJSON(t *testing.T) {
	for _, version := range []int{1, 2, 3} {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			raw := fmt.Sprintf(`{
    "format_version":%d,"task_id":42,"exploration_id":7,
    "tables":{"tasks":[{"id":42,"name":"preserved"}],"assets":[],"llm_records":[]},
    "data_counts":{"tasks":1,"assets":0,"llm_records":0,"traffic":2},
    "aggregate_stats":{
     "tokens":{"calls":2,"input_tokens":9007199254740993,"output_tokens":3,"cache_read_tokens":4,"cache_write_tokens":5},
     "token_profiles":[{"profile_name":"main","calls":2,"tasks":1,"input_tokens":6,"output_tokens":3,"cache_read_tokens":4,"cache_write_tokens":5}],
     "token_daily":[],"skills":{"read":2},"skill_stats":[],"missing_skill_stats":[],
     "tools":{"tool":2},"findings":{"high":1},"finding_stats":{"total":1,"pending":1,"high":1,"vulnclasses":["class"]}
    }
   }`, version)
			var snapshot TaskArchiveSnapshot
			require.NoError(t, json.Unmarshal([]byte(raw), &snapshot))
			require.NoError(t, snapshot.ValidateFormat())
			require.Len(t, snapshot.Tables.Tasks, 1)
			require.Equal(t, int64(42), snapshot.Tables.Tasks[0].ID)
			require.Equal(t, "preserved", snapshot.Tables.Tasks[0].Name)
			require.Equal(t, int64(1), snapshot.DataCounts.Tasks)
			require.Equal(t, int64(2), snapshot.DataCounts.Traffic)
			require.Equal(t, int64(9007199254740993), snapshot.AggregateStats.Tokens.InputTokens)
			require.Equal(t, 6, snapshot.AggregateStats.TokenProfiles[0].InputTokens)
			require.Equal(t, 2, snapshot.AggregateStats.Skills["read"])
			require.Equal(t, int64(2), snapshot.AggregateStats.Tools["tool"])
			require.Equal(t, 1, snapshot.AggregateStats.FindingStats.High)
			encoded, err := json.Marshal(snapshot)
			require.NoError(t, err)
			require.NotContains(t, string(encoded), `"streamed_tables"`)
			var roundTrip TaskArchiveSnapshot
			require.NoError(t, json.Unmarshal(encoded, &roundTrip))
			require.Equal(t, snapshot, roundTrip)
		})
	}
}

func TestTaskArchiveStreamMetadataJSON(t *testing.T) {
	for _, raw := range []string{
		`{"other":"database/other.ndjson"}`,
		`{"llm_records":"database/llm_records.ndjson","other":"database/other.ndjson"}`,
		`{"llm_records":"wrong.ndjson"}`,
		`{"llm_records":""}`,
		`{"llm_records":null}`,
		`{"llm_records":12}`,
	} {
		t.Run(raw, func(t *testing.T) {
			var snapshot TaskArchiveSnapshot
			err := json.Unmarshal([]byte(`{"format_version":3,"streamed_tables":`+raw+`}`), &snapshot)
			if err == nil {
				err = snapshot.ValidateFormat()
			}
			require.ErrorIs(t, err, ErrTaskArchiveFormatMismatch)
		})
	}
	for _, raw := range []string{`{}`, `null`, `{"llm_records":"database/llm_records.ndjson"}`} {
		var snapshot TaskArchiveSnapshot
		require.NoError(t, json.Unmarshal([]byte(`{"format_version":3,"streamed_tables":`+raw+`}`), &snapshot))
		require.NoError(t, snapshot.ValidateFormat())
		encoded, err := json.Marshal(snapshot)
		require.NoError(t, err)
		if snapshot.StreamedTables.LLMRecords != nil {
			require.Contains(t, string(encoded), `"streamed_tables":{"llm_records":"database/llm_records.ndjson"}`)
		} else {
			require.NotContains(t, string(encoded), `"streamed_tables"`)
		}
	}
}

func TestTaskArchiveTypedRows(t *testing.T) {
	var snapshot TaskArchiveSnapshot
	require.NoError(t, snapshot.SetTable("assets", json.RawMessage(`[{"id":9007199254740993,"domain":null,"root_domain":"","port":0,"extra":{"counter":9007199254740993}}]`), 1))
	asset := snapshot.Tables.Assets[0]
	require.Equal(t, int64(9007199254740993), asset.ID)
	require.Nil(t, asset.Domain)
	require.NotNil(t, asset.RootDomain)
	require.Empty(t, *asset.RootDomain)
	require.NotNil(t, asset.Port)
	require.Zero(t, *asset.Port)
	require.Contains(t, string(asset.Extra), "9007199254740993")

	// An unsupported column or invalid field type must fail before data is lost.
	for _, raw := range []string{
		`[{"id":1,"future_column":"unsupported"}]`,
		`[{"id":"wrong type"}]`,
		`[{"id":9223372036854775808}]`,
	} {
		require.ErrorIs(t, snapshot.SetTable("assets", json.RawMessage(raw), 2), ErrTaskArchiveFormatMismatch)
		require.Equal(t, int64(1), snapshot.DataCounts.Assets)
		require.Equal(t, asset, snapshot.Tables.Assets[0])
		var decoded TaskArchiveSnapshot
		require.ErrorIs(t, json.Unmarshal([]byte(`{"tables":{"assets":`+raw+`}}`), &decoded), ErrTaskArchiveFormatMismatch)
	}
}
