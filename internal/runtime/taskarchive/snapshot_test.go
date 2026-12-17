package taskarchive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockio "github.com/Autumn-27/artex/_mocks/io"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestSnapshotTaskArchiveWithLLMRecords(t *testing.T) {
	var tables dto.TaskArchiveTables
	require.NoError(t, json.Unmarshal([]byte(`{"assets":[{"id":9,"domain":" Example.COM ","ip":" 192.0.2.1 ","url":"https://EXAMPLE.com:8443/a"},{"url":"https://Other.example/a"}],"findings":[],"llm_records":[]}`), &tables))
	first, second := "first", "second"
	want := []dto.TaskArchiveLLMRecord{{ID: 1, RawResponse: &first}, {ID: 2, RawResponse: &second}}
	data := &db.TaskArchiveData{TaskID: 42, ExplorationID: 7, SourceTaskIDs: []int64{3}, ExclusiveHosts: []string{"example.com"}, ExclusiveAssetIDs: []int64{9}, Tables: tables, LLMRecordCount: 2, TokenStatistics: db.TaskArchiveTokenStatistics{Totals: db.TaskArchiveTokenTotals{Calls: 2}}}
	store := mockdb.NewMockTaskArchiveStore(t)
	store.EXPECT().ReadTaskArchive(mock.Anything, int64(42), mock.Anything).RunAndReturn(func(ctx context.Context, id int64, records chan<- dto.TaskArchiveLLMRecord) (*db.TaskArchiveData, error) {
		defer close(records)
		for _, row := range want {
			records <- row
		}
		return data, nil
	}).Once()
	w := &worker{store: store}
	before := time.Now()
	var output bytes.Buffer
	snapshot, err := w.snapshotTaskArchive(t.Context(), 42, &output)
	require.NoError(t, err)
	require.Equal(t, dto.TaskArchiveFormatVersion, snapshot.FormatVersion)
	require.False(t, snapshot.CreatedAt.Before(before))
	require.False(t, snapshot.CreatedAt.After(time.Now()))
	require.Equal(t, data.TaskID, snapshot.TaskID)
	require.Equal(t, data.ExplorationID, snapshot.ExplorationID)
	require.Equal(t, data.SourceTaskIDs, snapshot.SourceTaskIDs)
	require.Equal(t, data.ExclusiveHosts, snapshot.ExclusiveHosts)
	require.Equal(t, data.ExclusiveAssetIDs, snapshot.ExclusiveAssetIDs)
	require.Equal(t, []string{"192.0.2.1", "example.com", "other.example"}, snapshot.Hosts)
	require.Equal(t, dto.TaskArchiveDataCounts{Assets: 2, LLMRecords: 2}, snapshot.DataCounts)
	require.Equal(t, int64(2), snapshot.AggregateStats.Tokens.Calls)
	require.NotNil(t, snapshot.Tables.Findings)
	require.NotNil(t, snapshot.Tables.LLMRecords)
	require.Empty(t, snapshot.Tables.LLMRecords)
	require.Equal(t, dto.TaskArchiveLLMRecordsPath, *snapshot.StreamedTables.LLMRecords)
	decoder := json.NewDecoder(&output)
	for _, expected := range want {
		var got dto.TaskArchiveLLMRecord
		require.NoError(t, decoder.Decode(&got))
		require.Equal(t, expected, got)
	}
	var extra dto.TaskArchiveLLMRecord
	require.ErrorIs(t, decoder.Decode(&extra), io.EOF)
}

func TestSnapshotStreamFailureCancelsAndWaitsForProducer(t *testing.T) {
	failure := errors.New("write failed")
	store := mockdb.NewMockTaskArchiveStore(t)
	stopped := make(chan struct{})
	store.EXPECT().ReadTaskArchive(mock.Anything, int64(42), mock.Anything).RunAndReturn(func(ctx context.Context, id int64, records chan<- dto.TaskArchiveLLMRecord) (*db.TaskArchiveData, error) {
		defer close(stopped)
		defer close(records)
		for id := int64(1); ; id++ {
			select {
			case records <- dto.TaskArchiveLLMRecord{ID: id}:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
	}).Once()
	w := &worker{store: store}
	writer := mockio.NewMockWriter(t)
	writer.EXPECT().Write(mock.Anything).Return(0, failure).Once()
	snapshot, err := w.snapshotTaskArchive(t.Context(), 42, writer)
	require.ErrorIs(t, err, failure)
	require.Nil(t, snapshot)
	select {
	case <-stopped:
	default:
		t.Fatal("producer must exit before returning")
	}
}

func TestSnapshotStoreFailure(t *testing.T) {
	failure := errors.New("transaction failed")
	store := mockdb.NewMockTaskArchiveStore(t)
	store.EXPECT().ReadTaskArchive(mock.Anything, int64(42), mock.Anything).RunAndReturn(func(ctx context.Context, id int64, records chan<- dto.TaskArchiveLLMRecord) (*db.TaskArchiveData, error) {
		records <- dto.TaskArchiveLLMRecord{ID: 1}
		close(records)
		return nil, failure
	}).Once()
	w := &worker{store: store}
	snapshot, err := w.snapshotTaskArchive(t.Context(), 42, io.Discard)
	require.Nil(t, snapshot)
	require.ErrorIs(t, err, failure)
}

func TestSnapshotRejectsNilWriter(t *testing.T) {
	w := &worker{store: mockdb.NewMockTaskArchiveStore(t)}
	snapshot, err := w.snapshotTaskArchive(t.Context(), 42, nil)
	require.Nil(t, snapshot)
	require.Error(t, err)
}

func TestArchiveStatisticsFormat(t *testing.T) {
	lastUsed := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	data := &db.TaskArchiveData{
		TokenStatistics: db.TaskArchiveTokenStatistics{Totals: db.TaskArchiveTokenTotals{Calls: 2, InputTokens: 16, OutputTokens: 11, CacheReadTokens: 5, CacheWriteTokens: 3},
			Profiles: []db.ProfileUsage{{ProfileName: "profile", Calls: 2, Tasks: 1, InputTokens: 16, OutputTokens: 11, CacheReadTokens: 5, CacheWriteTokens: 3}},
			Daily:    []db.ProfileDayUsage{{ProfileName: "profile", Date: "2026-01-02", InputTokens: 16, OutputTokens: 11, CacheReadTokens: 5}}},
		SkillStatistics:        []db.SkillStat{{Skill: "known", Calls: 2, Tasks: 1, Agents: []string{"worker"}, LastUsed: &lastUsed}},
		MissingSkillStatistics: []db.SkillStat{{Skill: "missing", Calls: 1, Agents: []string{}, LastUsed: &lastUsed}},
		ToolCounts:             []db.TaskArchiveCount{{Name: "tool", Count: 3}},
		FindingStatistics: db.TaskArchiveFindingStatistics{Counts: []db.TaskArchiveCount{{Name: "high", Count: 1}, {Name: "unknown", Count: 1}},
			Summary: db.FindingStats{Total: 2, Pending: 1, High: 1, VulnClasses: []string{"class"}}},
	}
	stats := archiveStatistics(data)
	raw, err := json.Marshal(stats)
	require.NoError(t, err)
	require.JSONEq(t, `{
  "tokens":{"calls":2,"input_tokens":16,"output_tokens":11,"cache_read_tokens":5,"cache_write_tokens":3},
  "token_profiles":[{"profile_name":"profile","calls":2,"tasks":1,"input_tokens":16,"output_tokens":11,"cache_read_tokens":5,"cache_write_tokens":3}],
  "token_daily":[{"profile_name":"profile","date":"2026-01-02","input_tokens":16,"output_tokens":11,"cache_read_tokens":5}],
  "skills":{"known":2},
  "skill_stats":[{"skill":"known","calls":2,"tasks":1,"agents":["worker"],"last_used":"2026-01-02T03:04:05Z"}],
  "missing_skill_stats":[{"skill":"missing","calls":1,"tasks":0,"agents":[],"last_used":"2026-01-02T03:04:05Z"}],
  "tools":{"tool":3},"findings":{"high":1,"unknown":1},
  "finding_stats":{"total":2,"pending":1,"critical":0,"high":1,"medium":0,"low":0,"vulnclasses":["class"]}
 }`, string(raw))
	// Existing reporting code must still decode the summary without losing data.
	var restored db.TaskArchiveAggregate
	require.NoError(t, json.Unmarshal(raw, &restored))
	require.Equal(t, 16, restored.TokenProfiles[0].InputTokens)
	require.Equal(t, 2, restored.Skills["known"])
	require.Equal(t, 3, restored.Tools["tool"])
	require.Equal(t, 2, restored.FindingStats.Total)
}

func TestArchiveStatisticsEmptyCollections(t *testing.T) {
	data := &db.TaskArchiveData{}
	stats := archiveStatistics(data)
	raw, err := json.Marshal(stats)
	require.NoError(t, err)
	require.JSONEq(t, `{
  "tokens":{"calls":0,"input_tokens":0,"output_tokens":0,"cache_read_tokens":0,"cache_write_tokens":0},
  "token_profiles":[],"token_daily":[],"skills":{},"skill_stats":[],"missing_skill_stats":[],"tools":{},"findings":{},
  "finding_stats":{"total":0,"pending":0,"critical":0,"high":0,"medium":0,"low":0,"vulnclasses":[]}
 }`, string(raw))
}

func TestSnapshotApplicationCancellationJoinsReader(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	store := mockdb.NewMockTaskArchiveStore(t)
	stopped := make(chan struct{})
	store.EXPECT().ReadTaskArchive(mock.Anything, int64(42), mock.Anything).RunAndReturn(func(reader context.Context, _ int64, records chan<- dto.TaskArchiveLLMRecord) (*db.TaskArchiveData, error) {
		defer close(stopped)
		defer close(records)
		cancel()
		select {
		case <-reader.Done():
			return nil, reader.Err()
		case <-time.After(3 * time.Second):
			return nil, errors.New("application cancellation did not reach the reader")
		}
	}).Once()
	w := &worker{store: store}
	_, err := w.snapshotTaskArchive(ctx, 42, io.Discard)
	require.ErrorIs(t, err, context.Canceled)
	select {
	case <-stopped:
	default:
		t.Fatal("snapshot returned before producer cleanup")
	}
}
