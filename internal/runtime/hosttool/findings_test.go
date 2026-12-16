package hosttool

import (
	"encoding/json"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestFindingPreviewAllowsInheritedReadsOnly(t *testing.T) {
	records := mockdb.NewMockFindingStore(t)
	registry := mockruntime.NewMockTaskRegistry(t)
	evidence := mockruntime.NewMockEvidence(t)
	tools := Findings{Registry: registry, Records: records, Evidence: evidence}
	ctx := agent.WithRunInfo(t.Context(), agent.RunInfo{TaskID: 10})
	owner := int64(7)
	records.EXPECT().GetFinding(int64(5)).Return(&db.DBFinding{TaskID: &owner}, nil).Twice()
	registry.EXPECT().ResolveExplorationTask("10").Return(dto.ExplorationTask{ID: "10", SourceTaskIDs: []int64{7}}, true).Twice()
	evidence.EXPECT().PreviewBinding(ctx, int64(5), int64(6), "response", int64(1), int64(8)).Return("head", dto.FindingEvidencePreview{Content: "sample"}, nil).Once()
	result, err := tools.toolGetFindingTraffic().Call(ctx, json.RawMessage(`{"finding_id":"5","binding_id":6,"offset":1,"length":8}`), nil)
	require.NoError(t, err)
	require.False(t, result.IsError)
	require.JSONEq(t, `{"binding_id":"6","head":"head","body":{"content":"sample","offset":0,"total":0,"next_offset":0,"truncated":false,"binary":false}}`, result.Content[0].Text)
	require.EqualError(t, tools.agentFindingTrafficAccess(ctx, 5, true), "继承漏洞的流量证据只读，请到来源任务修改")
}
