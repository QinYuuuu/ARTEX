package task

import (
	"fmt"
	"log"
	"net"
	"strconv"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
)

type initializer struct {
	providers Models
	assets    db.AssetStore
	nodes     db.ExplorationNodeStore
	anchors   db.ExplorationAnchorStore
	edges     db.ExplorationEdgeStore
}

// prepare runs inside the task operation barrier. The engine decides whether
// to start the first planner round after preparation, so do not notify it here.
func (s *initializer) prepare(info dto.TaskInfo, text string, first bool) {
	s.seed(info, text)
	if first {
		s.seedFirstIntent(info)
	}
}

func (s *initializer) seed(t dto.TaskInfo, text string) {
	scheme, host, port, ok := parseTarget(text)
	if !ok {
		log.Printf("[seed] task %s: 未能从 %q 解析出目标 host/IP，不创建站点（请手动配置 scope）", t.ID, text)
		return
	}
	// Never treat the configured LLM gateway as a target.
	_, model, _ := s.providers.GlobalProvider()
	if gw := llmHost(model.BaseURL); gw != "" && host == gw {
		log.Printf("[seed] task %s: 目标 %q 是 LLM 网关，拒绝作为渗透目标", t.ID, host)
		return
	}

	u := scheme + "://" + host
	if !(scheme == "https" && port == 443) && !(scheme == "http" && port == 80) {
		u += ":" + strconv.Itoa(port)
	}
	if as := s.assets; as != nil {
		var rootID int64
		taskID, _ := strconv.ParseInt(t.ID, 10, 64)
		if net.ParseIP(host) != nil {
			rootID, _ = as.UpsertIP(db.UpsertIPReq{IP: host, TaskID: taskID})
		} else if scheme == "https" || scheme == "http" {
			rootID, _ = as.UpsertHTTPService(db.UpsertHTTPServiceReq{URL: u, TaskID: taskID})
		} else {
			rootID, _ = as.UpsertRootDomain(db.UpsertRootDomainReq{Domain: host, TaskID: taskID})
		}
		if rootID > 0 {
			_ = as.SetTaskAssetSource(taskID, rootID, "task", "由任务描述或目标初始化", nil)
			if origin, _ := s.nodes.OriginFactID(t.ExplorationID); origin > 0 {
				_ = s.anchors.Anchor(origin, rootID)
			}
		}
	}
	log.Printf("[seed] task %s: 目标站点 %s", t.ID, u)
}

// If the optional intent cannot be created, the normal planner flow still runs.
func (s *initializer) seedFirstIntent(t dto.TaskInfo) {
	summary := fmt.Sprintf("完成任务目标：%s（任务：%s）", t.Goal, t.Description)
	id, err := s.nodes.AddIntent(t.ExplorationID, map[string]any{"summary": summary}, 8, nil, "seed")
	if err != nil {
		log.Printf("[seed] task %s: 下发种子意图失败: %v", t.ID, err)
		return
	}
	if origin, _ := s.nodes.OriginFactID(t.ExplorationID); origin > 0 {
		_ = s.edges.Link(t.ExplorationID, origin, db.RelDerivedFrom, id)
	}
	log.Printf("[seed] task %s: 已下发种子意图 #%d", t.ID, id)
}
