package exploration

import (
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
)

func i64s(v int64) string                  { return strconv.FormatInt(v, 10) }
func rfc3339(t time.Time) string           { return t.Format(time.RFC3339) }
func rawString(raw json.RawMessage) string { return string(raw) }

func nodeDTO(n *db.Node) dto.ExplorationNode {
	d := dto.ExplorationNode{
		ID:           i64s(n.ID),
		Type:         n.Kind,
		Payload:      rawString(n.Payload),
		DeleteReason: n.DeleteReason,
		Priority:     n.Priority,
		State:        n.State,
		Origin:       n.Origin,
		TS:           rfc3339(n.CreatedAt),
	}
	if n.SourceTaskID > 0 {
		d.SourceTaskID = i64s(n.SourceTaskID)
	}
	d.Inherited = n.Inherited
	return d
}

func nodeDTOs(in []*db.Node) []dto.ExplorationNode {
	out := make([]dto.ExplorationNode, 0, len(in))
	for _, n := range in {
		out = append(out, nodeDTO(n))
	}
	return out
}

func edgeDTO(e db.Edge) dto.ExplorationEdge {
	return dto.ExplorationEdge{Src: i64s(e.From), Dst: i64s(e.To), Rel: e.Rel}
}

func edgeDTOs(in []db.Edge) []dto.ExplorationEdge {
	out := make([]dto.ExplorationEdge, 0, len(in))
	for _, e := range in {
		out = append(out, edgeDTO(e))
	}
	return out
}

func assetLabel(a *db.Asset) string {
	switch {
	case a.URL != "":
		if a.Method != "" {
			return a.Method + " " + a.URL
		}
		return a.URL
	case a.Domain != "":
		if a.Port != nil && *a.Port > 0 {
			return fmt.Sprintf("%s:%d", a.Domain, *a.Port)
		}
		return a.Domain
	case a.IP != "":
		if a.Port != nil && *a.Port > 0 {
			return fmt.Sprintf("%s:%d", a.IP, *a.Port)
		}
		return a.IP
	case a.AppName != "":
		return a.AppName
	case a.BundleID != "":
		return a.BundleID
	case a.ServiceName != "":
		return a.ServiceName
	case a.RootDomain != "":
		return a.RootDomain
	default:
		return "#" + i64s(a.ID)
	}
}

func assetDTOs(ids []int64, assets map[int64]*db.Asset) []dto.ExplorationAsset {
	var out []dto.ExplorationAsset
	for _, aid := range ids {
		if a := assets[aid]; a != nil {
			out = append(out, dto.ExplorationAsset{ID: i64s(a.ID), Type: a.Type, Label: assetLabel(a)})
		}
	}
	return out
}

func activityDTO(a db.Activity) dto.Activity {
	intent := ""
	if a.NodeID != nil {
		intent = i64s(*a.NodeID)
	}
	d := dto.Activity{
		Seq:              a.ID,
		IntentID:         intent,
		Worker:           a.Worker,
		TS:               rfc3339(a.CreatedAt),
		Kind:             a.Kind,
		Tool:             a.Tool,
		ToolUseID:        a.ToolUseID,
		IsError:          a.IsError,
		Summary:          a.Summary,
		Detail:           a.Detail, // list endpoint leaves this empty (lazy)
		Metadata:         a.Metadata,
		InputTokens:      a.InputTokens,
		OutputTokens:     a.OutputTokens,
		CacheReadTokens:  a.CacheReadTokens,
		CacheWriteTokens: a.CacheWriteTokens,
		MainSeg:          a.MainSeg,
	}
	if a.SourceTaskID > 0 {
		d.SourceTaskID = i64s(a.SourceTaskID)
	}
	d.Inherited = a.Inherited
	return d
}

func activityDTOs(in []db.Activity) []dto.Activity {
	out := make([]dto.Activity, 0, len(in))
	for _, a := range in {
		out = append(out, activityDTO(a))
	}
	return out
}

func tokenTotalDTO(u db.TokenUsage) dto.ExplorationTokenTotal {
	return dto.ExplorationTokenTotal{
		InputTokens:      u.InputTokens,
		OutputTokens:     u.OutputTokens,
		CacheReadTokens:  u.CacheReadTokens,
		CacheWriteTokens: u.CacheWriteTokens,
	}
}
