package tasks

import (
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	mockruntime "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/runtime"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func seedModels(t *testing.T, baseURL string) *mockruntime.MockModelRuntime {
	t.Helper()
	models := mockruntime.NewMockModelRuntime(t)
	models.EXPECT().Current().Return(dto.ModelConfig{BaseURL: baseURL}, "", false).Once()
	return models
}

func TestParseTarget(t *testing.T) {
	for _, tc := range []struct {
		text, scheme, host string
		port               int
	}{
		{"192.0.2.1 https://Demo.Example:9443/path", "https", "demo.example", 9443},
		{"http://demo.example", "http", "demo.example", 80},
		{"  Demo.Example  ", "https", "demo.example", 443},
		{"demo.example:8080", "http", "demo.example", 8080},
		{"192.0.2.1", "http", "192.0.2.1", 80},
		{"192.0.2.1:8443", "https", "192.0.2.1", 8443},
		{"无地址", "", "", 0},
	} {
		t.Run(tc.text, func(t *testing.T) {
			scheme, host, port, ok := parseTarget(tc.text)
			require.Equal(t, tc.host != "", ok)
			require.Equal(t, tc.scheme, scheme)
			require.Equal(t, tc.host, host)
			require.Equal(t, tc.port, port)
		})
	}
}

func TestTaskPreparationPreparesAssetBeforeOptionalIntent(t *testing.T) {
	info := dto.TaskInfo{ID: "7", ExplorationID: 70, Description: "示例", Goal: "检查"}
	assets := mockdb.NewMockAssetStore(t)
	nodes := mockdb.NewMockExplorationNodeStore(t)
	anchors := mockdb.NewMockExplorationAnchorStore(t)
	edges := mockdb.NewMockExplorationEdgeStore(t)
	const taskID, assetID, originID, intentID int64 = 7, 10, 20, 30
	mock.InOrder(
		assets.EXPECT().UpsertHTTPService(db.UpsertHTTPServiceReq{TaskID: taskID, URL: "https://demo.example"}).Return(assetID, nil).Once(),
		assets.EXPECT().SetTaskAssetSource(taskID, assetID, "task", "由任务描述或目标初始化", (*int64)(nil)).Return(nil).Once(),
		nodes.EXPECT().OriginFactID(info.ExplorationID).Return(originID, nil).Once(),
		anchors.EXPECT().Anchor(originID, assetID).Return(nil).Once(),
		nodes.EXPECT().AddIntent(info.ExplorationID, map[string]any{"summary": "完成任务目标：检查（任务：示例）"}, 8, []int64(nil), "seed").Return(intentID, nil).Once(),
		nodes.EXPECT().OriginFactID(info.ExplorationID).Return(originID, nil).Once(),
		edges.EXPECT().Link(info.ExplorationID, originID, db.RelDerivedFrom, intentID).Return(nil).Once(),
	)
	s := &service{providers: seedModels(t, ""), assets: assets, nodes: nodes, anchors: anchors, edges: edges}
	s.prepare(info, "https://Demo.Example:443/path", true)
}

func TestTaskPreparationSkipsModelHostAndUnparseableInput(t *testing.T) {
	s := &service{
		providers: seedModels(t, "https://Model.Example:9443/v1"),
		assets:    mockdb.NewMockAssetStore(t),
		nodes:     mockdb.NewMockExplorationNodeStore(t),
	}
	info := dto.TaskInfo{ID: "7", ExplorationID: 70}
	s.prepare(info, "model.example", false)
	s.prepare(info, "无地址", false)
}

func TestTaskPreparationKeepsWritesBestEffort(t *testing.T) {
	info := dto.TaskInfo{ID: "7", ExplorationID: 70}
	assets := mockdb.NewMockAssetStore(t)
	nodes := mockdb.NewMockExplorationNodeStore(t)
	failure := errors.New("write failed")
	assets.EXPECT().UpsertIP(db.UpsertIPReq{TaskID: 7, IP: "192.0.2.1"}).Return(0, failure).Once()
	nodes.EXPECT().AddIntent(info.ExplorationID, mock.Anything, 8, []int64(nil), "seed").Return(0, failure).Once()
	s := &service{providers: seedModels(t, ""), assets: assets, nodes: nodes}
	s.prepare(info, "192.0.2.1", true)
}
