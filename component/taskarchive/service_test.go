package taskarchive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockio "github.com/Autumn-27/artex/_mocks/io"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/common/tests/testcontainer"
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
	service := &service{store: store}
	before := time.Now()
	var output bytes.Buffer
	snapshot, err := service.SnapshotTaskArchiveWithLLMRecords(42, &output)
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
	service := &service{store: store}
	writer := mockio.NewMockWriter(t)
	writer.EXPECT().Write(mock.Anything).Return(0, failure).Once()
	snapshot, err := service.SnapshotTaskArchiveWithLLMRecords(42, writer)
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
	service := &service{store: store}
	snapshot, err := service.SnapshotTaskArchiveWithLLMRecords(42, io.Discard)
	require.Nil(t, snapshot)
	require.ErrorIs(t, err, failure)
}

func TestSnapshotRejectsNilWriter(t *testing.T) {
	service := &service{store: mockdb.NewMockTaskArchiveStore(t)}
	snapshot, err := service.SnapshotTaskArchiveWithLLMRecords(42, nil)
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
	stats := (&service{}).archiveStatistics(data)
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
	stats := (&service{}).archiveStatistics(data)
	raw, err := json.Marshal(stats)
	require.NoError(t, err)
	require.JSONEq(t, `{
  "tokens":{"calls":0,"input_tokens":0,"output_tokens":0,"cache_read_tokens":0,"cache_write_tokens":0},
  "token_profiles":[],"token_daily":[],"skills":{},"skill_stats":[],"missing_skill_stats":[],"tools":{},"findings":{},
  "finding_stats":{"total":0,"pending":0,"critical":0,"high":0,"medium":0,"low":0,"vulnclasses":[]}
 }`, string(raw))
}

func TestTaskArchiveStoreLifecycle(t *testing.T) {
	d, err := db.Open(testcontainer.StartPostgres(t))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, d.Close()) })
	llmStore := db.NewLLMStoreWithDB(d)
	require.NoError(t, llmStore.EnsureLLMUsageTable())
	require.NoError(t, llmStore.EnsureLLMRecordsTable())
	tasks := db.NewTaskStoreWithDB(d)
	store := db.NewTaskArchiveStoreWithDB(d)
	for _, mode := range []string{"inline", "streamed"} {
		t.Run(mode, func(t *testing.T) {
			task, err := tasks.CreateTaskWithOptions("archive lifecycle", "fixture", db.TaskCreateOptions{Name: mode})
			require.NoError(t, err)
			require.NoError(t, tasks.SetPaused(task.ID, true))
			assetID, err := db.NewAssetStoreWithDB(d).UpsertRootDomain(db.UpsertRootDomainReq{Domain: mode + ".example", TaskID: task.ID})
			require.NoError(t, err)
			var companyID int64
			require.NoError(t, d.BunDB.DB.QueryRow(`INSERT INTO companies(name,nkey) VALUES($1,$1) RETURNING id`, mode).Scan(&companyID))
			_, err = d.BunDB.DB.Exec(`UPDATE tasks SET company_id=$2 WHERE id=$1`, task.ID, companyID)
			require.NoError(t, err)
			require.NoError(t, llmStore.InsertLLMUsage(&db.LLMUsage{TaskID: fmt.Sprint(task.ID), ExplorationID: task.ExplorationID, InputTokens: 12}))
			require.NoError(t, llmStore.InsertLLMRecord(&db.LLMRecord{TaskID: fmt.Sprint(task.ID), RawRequest: "request", RawResponse: "response"}))
			seedTypedArchiveRows(t, d, task, assetID)
			job, err := store.QueueTaskArchive(task.ID)
			require.NoError(t, err)
			var stream bytes.Buffer
			snapshot, err := (&service{store: store}).SnapshotTaskArchiveWithLLMRecords(task.ID, &stream)
			require.NoError(t, err)
			if mode == "inline" {
				// Preserve coverage for restoring legacy manifests with inline records.
				inlineArchiveLLMRecords(t, snapshot, bytes.NewReader(stream.Bytes()))
			}
			// Exercise the manifest boundary before restoring typed rows.
			encoded, err := json.Marshal(snapshot)
			require.NoError(t, err)
			var decoded dto.TaskArchiveSnapshot
			require.NoError(t, json.Unmarshal(encoded, &decoded))
			snapshot = &decoded
			require.Contains(t, snapshot.ExclusiveAssetIDs, assetID)
			require.ErrorIs(t, store.CompleteTaskArchive(job.ID, snapshot, "/tmp/fixture", "fixture", 1, 1), db.ErrTaskArchiveState)
			claimed, err := store.ClaimTaskArchiveJob(t.Context())
			require.NoError(t, err)
			require.Equal(t, db.Archiving, claimed.State)
			require.NoError(t, store.CompleteTaskArchive(job.ID, snapshot, "/tmp/fixture", "fixture", 1, 1))
			live, err := tasks.GetTask(task.ID)
			require.NoError(t, err)
			require.Nil(t, live)
			_, err = d.BunDB.DB.Exec(`DELETE FROM companies WHERE id=$1`, companyID)
			require.NoError(t, err)
			_, err = store.QueueTaskArchiveRestore(job.ID)
			require.NoError(t, err)
			claimed, err = store.ClaimTaskArchiveJob(t.Context())
			require.NoError(t, err)
			require.Equal(t, db.Restoring, claimed.State)
			var warnings []string
			if mode == "streamed" {
				snapshot.DataCounts.LLMRecords++
				_, err = store.RestoreTaskArchiveWithLLMRecords(job.ID, snapshot, 0, bytes.NewReader(stream.Bytes()))
				require.ErrorContains(t, err, "does not match manifest")
				live, err = tasks.GetTask(task.ID)
				require.NoError(t, err)
				require.Nil(t, live, "failed restore must roll back the task and asset changes")
				snapshot.DataCounts.LLMRecords--
				warnings, err = store.RestoreTaskArchiveWithLLMRecords(job.ID, snapshot, 0, bytes.NewReader(stream.Bytes()))
			} else {
				warnings, err = store.RestoreTaskArchive(job.ID, snapshot, 0)
			}
			require.NoError(t, err)
			require.Contains(t, warnings, fmt.Sprintf("任务企业 %d 已删除，企业关联已跳过", companyID))
			live, err = tasks.GetTask(task.ID)
			require.NoError(t, err)
			require.Equal(t, mode, live.Name)
			var restoredCompanyID *int64
			require.NoError(t, d.BunDB.DB.QueryRow(`SELECT company_id FROM tasks WHERE id=$1`, task.ID).Scan(&restoredCompanyID))
			require.Nil(t, restoredCompanyID)
			var count int
			require.NoError(t, d.BunDB.DB.QueryRow(`SELECT count(*) FROM assets WHERE id=$1 AND $2=ANY(task_ids)`, assetID, task.ID).Scan(&count))
			require.Equal(t, 1, count)
			require.NoError(t, d.BunDB.DB.QueryRow(`SELECT count(*) FROM llm_records WHERE task_id=$1 AND raw_response='response'`, fmt.Sprint(task.ID)).Scan(&count))
			require.Equal(t, 1, count)
			var afterStream bytes.Buffer
			after, err := (&service{store: store}).SnapshotTaskArchiveWithLLMRecords(task.ID, &afterStream)
			require.NoError(t, err)
			if mode == "inline" {
				inlineArchiveLLMRecords(t, after, &afterStream)
			}
			// Task/global references and update triggers intentionally change these rows.
			beforeTables := snapshot.Tables
			beforeTables.Tasks, after.Tables.Tasks = nil, nil
			beforeTables.Explorations, after.Tables.Explorations = nil, nil
			if mode == "streamed" {
				beforeTables.LLMRecords, after.Tables.LLMRecords = nil, nil
			}
			archiveValues := func(tables dto.TaskArchiveTables) map[string]any {
				raw, err := json.Marshal(tables)
				require.NoError(t, err)
				decoder := json.NewDecoder(bytes.NewReader(raw))
				decoder.UseNumber()
				var values map[string]any
				require.NoError(t, decoder.Decode(&values))
				return values
			}
			beforeValues, afterValues := archiveValues(beforeTables), archiveValues(after.Tables)
			require.Len(t, afterValues, len(beforeValues))
			for name, want := range beforeValues {
				require.Equal(t, want, afterValues[name], "restored table %s", name)
			}
			var nullAudit bool
			require.NoError(t, d.BunDB.DB.QueryRow(`SELECT audit IS NULL FROM intercept_pending WHERE task_id=$1`, fmt.Sprint(task.ID)).Scan(&nullAudit))
			require.True(t, nullAudit, "SQL NULL audit must remain NULL")
			require.NoError(t, store.CompleteTaskArchiveRestore(job.ID))
		})
	}
}

func inlineArchiveLLMRecords(t *testing.T, snapshot *dto.TaskArchiveSnapshot, records io.Reader) {
	t.Helper()
	decoder := json.NewDecoder(records)
	for {
		var row dto.TaskArchiveLLMRecord
		err := decoder.Decode(&row)
		if errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err)
		snapshot.Tables.LLMRecords = append(snapshot.Tables.LLMRecords, row)
	}
	snapshot.StreamedTables.LLMRecords = nil
}

// Populate each row shape for the end-to-end archive/restore contract.
func seedTypedArchiveRows(t *testing.T, d *db.DB, task *db.Task, assetID int64) {
	t.Helper()
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := d.BunDB.DB.Exec(query, args...)
		require.NoError(t, err)
	}
	var nodeID, childID, findingID, profileID int64
	require.NoError(t, d.BunDB.DB.QueryRow(`INSERT INTO exploration_nodes(exploration_id,kind,state,payload,content_version,cold_since_round)
 VALUES($1,'intent','done',jsonb_build_object('asset_ids',jsonb_build_array($2::bigint),'counter',9007199254740993::bigint),3,7) RETURNING id`, task.ExplorationID, assetID).Scan(&nodeID))
	require.NoError(t, d.BunDB.DB.QueryRow(`INSERT INTO exploration_nodes(exploration_id,kind,state) VALUES($1,'fact','confirmed') RETURNING id`, task.ExplorationID).Scan(&childID))
	exec(`INSERT INTO exploration_edges(exploration_id,src_id,dst_id,rel) VALUES($1,$2,$3,'yields')`, task.ExplorationID, nodeID, childID)
	exec(`INSERT INTO exploration_anchors(node_id,asset_id) VALUES($1,$2)`, nodeID, assetID)
	exec(`INSERT INTO task_constraints(exploration_id,kind,text,origin) VALUES($1,'allow','fixture','')`, task.ExplorationID)
	exec(`INSERT INTO activity(exploration_id,node_id,kind,summary,metadata,input_tokens,main_seg) VALUES($1,$2,'fixture','', '{"counter":9007199254740993}',0,2)`, task.ExplorationID, nodeID)
	exec(`INSERT INTO task_asset_links(task_id,asset_id,source_node_id) VALUES($1,$2,$3) ON CONFLICT(task_id,asset_id) DO UPDATE SET source_node_id=EXCLUDED.source_node_id`, task.ID, assetID, nodeID)
	exec(`INSERT INTO task_scope(task_id,kind,domain,source) VALUES($1,'root_domain','fixture.example','manual')`, task.ID)
	source, err := db.NewTaskStoreWithDB(d).CreateTaskWithOptions("archive source", "fixture", db.TaskCreateOptions{})
	require.NoError(t, err)
	exec(`INSERT INTO task_relations(task_id,source_task_id) VALUES($1,$2)`, task.ID, source.ID)
	require.NoError(t, d.BunDB.DB.QueryRow(`INSERT INTO llm_profiles(name,format,model) VALUES($1,'openai','fixture') RETURNING id`, fmt.Sprintf("archive-%d", task.ID)).Scan(&profileID))
	exec(`INSERT INTO task_llm_profiles(task_id,profile_id,position,last_error) VALUES($1,$2,0,'')`, task.ID, profileID)
	require.NoError(t, d.BunDB.DB.QueryRow(`INSERT INTO findings(task_id,node_id,asset_ids,severity,evidence_version,report_evidence_version)
 VALUES($1,$2,jsonb_build_array($3::bigint),'low',6,5) RETURNING id`, task.ID, childID, assetID).Scan(&findingID))
	evidence := db.TrafficEvidenceSnapshot{SourceTrafficID: fmt.Sprintf("archive-%d", task.ID), CapturedAt: 123456, URL: "https://fixture.example/", Method: "GET", Status: 200, ReqHead: "GET / HTTP/1.1", RespHead: "HTTP/1.1 200 OK"}
	evidence.ID = db.TrafficSnapshotID(evidence)
	traffic, err := db.NewEvidenceStoreWithDB(d).Bind(t.Context(), findingID, func() ([]db.PreparedTrafficEvidence, error) {
		return []db.PreparedTrafficEvidence{{
			Ref:      db.TrafficRef{TrafficID: evidence.SourceTrafficID, Role: "supporting", Note: "fixture"},
			Snapshot: evidence,
		}}, nil
	})
	require.NoError(t, err)
	require.EqualValues(t, 7, traffic.Version)
	exec(`INSERT INTO skill_usage(task_id,exploration_id,skill,agent_key,found) VALUES($1,$2,'fixture','',false)`, task.ID, task.ExplorationID)
	exec(`INSERT INTO tool_usage(task_id,exploration_id,tool_key,agent_key) VALUES($1,$2,'fixture',NULL)`, task.ID, task.ExplorationID)
	exec(`INSERT INTO intercept_pending(task_id,tool_name,status,reason,decision_source,tool_input,audit)
 VALUES($1,'fixture','denied','','unknown','{"counter":9007199254740993}',NULL)`, fmt.Sprint(task.ID))
	key := fmt.Sprintf("archive-session-%d", task.ID)
	exec(`INSERT INTO side_question_sessions(session_key,task_id,exploration_id,intent_id,run_id,version,snapshot,memory)
 VALUES($1,$2,$3,$4,1,2,'{"fixture":true}','{"history":"fixture"}')`, key, task.ID, task.ExplorationID, nodeID)
	exec(`INSERT INTO side_question_requests(id,session_key,generation,client_id,question,status,model,snapshot_at,context_info,usage)
 VALUES($1,$1,0,'fixture','question','completed','{}',now(),'{"fixture":true}','{"input_tokens":19}')`, key)
	exec(`UPDATE assets SET root_domain='',record_value=ARRAY['a','b'],bound_domains=ARRAY['fixture.example'],
 open_ports=ARRAY['{"port":443,"counter":9007199254740993}'::jsonb],
 technologies=ARRAY['fixture'],auth=ARRAY['{"type":"fixture"}'::jsonb],params=ARRAY['{"name":"fixture"}'::jsonb],
 extra='{"counter":9007199254740993}',content_length=9007199254740993 WHERE id=$1`, assetID)
	// Include SQL NULLs in both inline and streamed LLM records.
	exec(`INSERT INTO llm_records(task_id,raw_request,raw_response,input_tokens) VALUES($1,NULL,'',0)`, fmt.Sprint(task.ID))
}
