package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	mockagent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/agent"
	mockcomponent "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/component"
	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func callReportFinding(t *testing.T, tools *ToolSet, body string) string {
	t.Helper()
	res, err := tools.addFinding().Call(t.Context(), json.RawMessage(body), nil)
	require.NoError(t, err)
	return res.Flatten()
}

func requireRecordedFinding(t *testing.T, result string, want *dto.RecordedFinding) {
	t.Helper()
	first, raw, ok := strings.Cut(result, "\n")
	require.True(t, ok, result)
	require.Equal(t, fmt.Sprintf("finding recorded: %d", want.NodeID), first)
	var got struct {
		dto.RecordedFinding
		Status string `json:"evidence_status"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &got))
	require.Equal(t, *want, got.RecordedFinding)
	require.Equal(t, "not_bound", got.Status)
}

func TestReportFindingOptionalTrafficWithoutCapture(t *testing.T) {
	tools := &ToolSet{ts: &Blackboard{id: 23, explorations: mockdb.NewMockExplorationStore(t)}, worker: "fixture"}
	tools.SetTaskID(17)
	recorder := mockagent.NewMockFindingRecorder(t)
	tools.SetFindingRecorder(recorder)
	input := dto.RecordFindingInput{
		TaskID: 17, ExplorationID: 23, Worker: "fixture", VulnClass: "TCP", Severity: "low",
		Summary: "verified TCP fixture", Evidence: "command output proves the finding",
	}
	var notices []string
	tools.notifyFinding = func(_ int64, summary string) { notices = append(notices, summary) }
	for i, refs := range []string{"", `,"traffic_refs":[]`, `,"traffic_refs":null`} {
		want := &dto.RecordedFinding{FindingID: int64(41 + i), NodeID: int64(91 + i), Traffic: &dto.FindingTraffic{Bindings: []dto.FindingTrafficBinding{}}}
		recorder.EXPECT().Record(mock.Anything, input, []dto.TrafficRef{}).Return(want, nil).Once()
		result := callReportFinding(t, tools, `{"vulnclass":"TCP","severity":"low","summary":"verified TCP fixture","evidence":"command output proves the finding"`+refs+`}`)
		requireRecordedFinding(t, result, want)
	}
	require.Equal(t, []string{input.Summary, input.Summary, input.Summary}, notices)
	require.EqualValues(t, 3, tools.writes.Findings)
}

func TestReportFindingAtomicContract(t *testing.T) {
	t.Parallel()
	options := mockcomponent.NewMockAgentOptions(t)
	options.EXPECT().FindingTrafficBindingEnabled().Return(true)
	store := mockdb.NewMockExplorationStore(t)
	tools := &ToolSet{ts: &Blackboard{id: 23, explorations: store}, worker: "fixture"}
	tools.SetAgentOptions(options)
	tools.SetTaskID(17)
	var notices []string
	tools.notifyFinding = func(_ int64, summary string) { notices = append(notices, summary) }
	recorder := mockagent.NewMockFindingRecorder(t)
	tools.SetFindingRecorder(recorder)
	input := dto.RecordFindingInput{TaskID: 17, ExplorationID: 23, Worker: "fixture", VulnClass: "TEST", Severity: "low", Summary: "fail"}
	recorder.EXPECT().Record(mock.Anything, input, []dto.TrafficRef{{TrafficID: "x", Role: "supporting"}}).
		Return(nil, errors.New("fixture persistence failed")).Once()
	got := callReportFinding(t, tools, `{"vulnclass":"TEST","summary":"fail","severity":"low","traffic_refs":[{"traffic_id":"x"}]}`)
	require.Contains(t, got, "persistence failed")
	require.Empty(t, notices)
	require.Zero(t, tools.writes.Findings)

	tools.SetFindingRecorder(nil)
	input.Summary = "legacy report"
	want := &dto.RecordedFinding{FindingID: 42, NodeID: 93, Traffic: &dto.FindingTraffic{Bindings: []dto.FindingTrafficBinding{}}}
	store.EXPECT().RecordFinding(mock.Anything, input).Return(want, nil).Once()
	got = callReportFinding(t, tools, `{"vulnclass":"TEST","summary":"legacy report","severity":"low"}`)
	requireRecordedFinding(t, got, want)
	require.Equal(t, []string{input.Summary}, notices)

	got = callReportFinding(t, tools, `{"vulnclass":"TEST","summary":"no storage","severity":"low","traffic_refs":[{"traffic_id":"x"}]}`)
	require.Contains(t, got, "未登记")
	require.Equal(t, []string{input.Summary}, notices)
	require.EqualValues(t, 1, tools.writes.Findings)
}
