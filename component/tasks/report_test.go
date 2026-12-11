package tasks

import (
	"encoding/json"
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	legacy "github.com/Autumn-27/artex/internal/compat/tasks"
	"github.com/stretchr/testify/require"
)

func TestReportContentAndBestEffort(t *testing.T) {
	for _, tc := range []struct {
		name  string
		err   error
		empty bool
	}{
		{name: "content"},
		{name: "partial results", err: errors.New("partial query failure")},
		{name: "failed queries", err: errors.New("query failure"), empty: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := mockdb.NewMockExplorationStore(t)
			assets := mockdb.NewMockAssetStore(t)
			var findings []*db.Node
			if !tc.empty {
				findings = []*db.Node{
					{Kind: db.KindFinding, Payload: json.RawMessage(`{"name":"低危发现","severity":"low","summary":"低危摘要"}`)},
					{Kind: db.KindFinding, Payload: json.RawMessage(`{"name":"高危发现","severity":"high","summary":"高危摘要","evidence":{"poc":"已记录的示例证据"}}`)},
				}
			}
			store.EXPECT().ListByKind(db.KindFinding, 1000).Return(findings, tc.err).Once()
			for _, typ := range []string{"root_domain", "ip", "subdomain", "app", "service", "endpoint"} {
				var rows []*db.Asset
				if !tc.empty && (typ == "root_domain" || typ == "ip") {
					rows = []*db.Asset{{}, {}}
				}
				assets.EXPECT().QueryByType(typ, 100000, 0).Return(rows, tc.err).Once()
			}
			s := &service{
				runtime: legacy.Bindings{ResolveReportTaskFunc: func(id string) (dto.TaskReportSource, bool) {
					require.Equal(t, "active", id)
					return dto.TaskReportSource{Description: "任务标题", Goal: "任务目标", ExplorationID: 70}, true
				}},
				explorations: func(id int64) db.ExplorationStore {
					require.EqualValues(t, 70, id)
					return store
				},
				assets: assets,
			}
			markdown, err := s.Report(t.Context(), "active")
			require.NoError(t, err)
			require.Contains(t, markdown, "# 渗透测试报告 — 任务标题\n")
			require.Contains(t, markdown, "- **任务目标**：任务目标\n")
			require.Regexp(t, `生成时间\*\*：[0-9]{4}-[0-9]{2}-[0-9]{2} [0-9]{2}:[0-9]{2}:[0-9]{2}`, markdown)
			if tc.empty {
				require.Contains(t, markdown, "确认发现：**0** 个")
				require.Contains(t, markdown, "- 资产：\n")
				require.Contains(t, markdown, "_本次未确认漏洞。_")
			} else {
				require.Contains(t, markdown, "确认发现：**2** 个")
				require.Contains(t, markdown, "- 资产：ip 2、root_domain 2\n")
				require.Contains(t, markdown, "### 1. [HIGH] 高危发现")
				require.Contains(t, markdown, "### 2. [LOW] 低危发现")
				require.Contains(t, markdown, "```\n已记录的示例证据\n```")
			}
		})
	}
}

func TestReportMissingTask(t *testing.T) {
	for _, id := range []string{"", "active", "missing", " 7 ", "007"} {
		t.Run(id, func(t *testing.T) {
			s := &service{runtime: legacy.Bindings{ResolveReportTaskFunc: func(key string) (dto.TaskReportSource, bool) {
				require.Equal(t, id, key)
				return dto.TaskReportSource{}, false
			}}}
			markdown, err := s.Report(t.Context(), id)
			require.Empty(t, markdown)
			require.EqualError(t, err, "no active task")
			var appErr *apperrors.Error
			require.ErrorAs(t, err, &appErr)
			require.Equal(t, apperrors.NotFound, appErr.Kind)
		})
	}
}
