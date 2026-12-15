package chat

import (
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestFallbackChatCommands(t *testing.T) {
	const expID int64 = 42
	for _, message := range []string{"  意图   x  ", "intent x"} {
		t.Run(message, func(t *testing.T) {
			nodes := mockdb.NewMockExplorationNodeStore(t)
			nodes.EXPECT().AddIntent(expID, map[string]any{"summary": "x"}, 9, []int64(nil), "human").Return(1, nil).Once()
			s := &service{nodes: nodes}
			require.Equal(t, "已注入一条高优先级意图：x", s.fallbackChat(expID, message))
		})
	}

	t.Run("hint remains best effort", func(t *testing.T) {
		nodes := mockdb.NewMockExplorationNodeStore(t)
		nodes.EXPECT().AddNode(expID, db.KindHint, map[string]any{"text": "x"}, 0, "active", "human", []int64(nil)).
			Return(0, errors.New("write failed")).Once()
		s := &service{nodes: nodes}
		require.Equal(t, "已记录提示，规划者下次会读到：x", s.fallbackChat(expID, " hint x "))
	})
}

func TestFallbackChatSummary(t *testing.T) {
	const expID int64 = 42
	assets := mockdb.NewMockAssetStore(t)
	assets.EXPECT().CountsByType().Return(map[string]int{"ip": 2, "domain": 3}, nil).Once()
	nodes := mockdb.NewMockExplorationNodeStore(t)
	nodes.EXPECT().ListByKind(expID, db.KindFinding, 1000).Return([]*db.Node{{}}, nil).Once()
	nodes.EXPECT().Frontier(expID, 1000).Return([]*db.Node{{}, {}}, nil).Once()
	s := &service{assets: assets, nodes: nodes}
	require.Equal(t, `（规则模式，未配置 LLM）当前态势：资产 5，待领意图 2，确认发现 1。
可用指令：以"意图 ..."注入意图，"提示 ..."给规划者提示。`, s.fallbackChat(expID, "当前进度"))
}
