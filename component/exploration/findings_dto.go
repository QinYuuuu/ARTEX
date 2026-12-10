package exploration

import (
	"encoding/json"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
)

type findingPayload struct {
	VulnClass string          `json:"vulnclass"`
	Name      string          `json:"name"`
	Severity  string          `json:"severity"`
	Summary   string          `json:"summary"`
	Evidence  json.RawMessage `json:"evidence"`
}

func findingDTO(n *db.Node) dto.Finding {
	var p findingPayload
	_ = json.Unmarshal(n.Payload, &p)
	d := dto.Finding{
		ID:        i64s(n.ID),
		VulnClass: p.VulnClass,
		Name:      p.Name,
		Severity:  p.Severity,
		Status:    db.FindingPending,
		Summary:   p.Summary,
		Evidence:  rawString(p.Evidence),
		TS:        rfc3339(n.CreatedAt),
	}
	if n.SourceTaskID > 0 {
		d.SourceTaskID = i64s(n.SourceTaskID)
	}
	d.Inherited = n.Inherited
	return d
}

func findingDTOsForOwner(taskID, description string, in []*db.Node, meta map[int64]db.FindingMeta, assets map[int64]*db.Asset) []dto.Finding {
	out := make([]dto.Finding, 0, len(in))
	for _, n := range in {
		d := findingDTO(n)
		d.TaskID = taskID
		d.TaskDescription = description
		if m, ok := meta[n.ID]; ok {
			d.FindingID = i64s(m.ID)
			d.Status = m.Status
			d.TrafficCount = m.TrafficCount
			d.Assets = assetDTOs(m.AssetIDs, assets)
		}
		out = append(out, d)
	}
	return out
}

func findingFromDB(f *db.DBFinding, assets map[int64]*db.Asset) dto.Finding {
	status := f.Status
	if status == "" {
		status = db.FindingPending
	}
	d := dto.Finding{
		ID:           i64s(f.ID),
		FindingID:    i64s(f.ID),
		TrafficCount: f.TrafficCount, EvidenceVersion: f.EvidenceVersion, ReportEvidenceVersion: f.ReportEvidenceVersion,
		ReportStale: f.Report != "" && f.EvidenceVersion != f.ReportEvidenceVersion, TrafficBindings: trafficBindings(f.TrafficBindings),
		VulnClass: f.VulnClass,
		Name:      f.Name,
		Severity:  f.Severity,
		Status:    status,
		Summary:   f.Summary,
		Evidence:  f.Evidence,
		Report:    f.Report,
		TS:        rfc3339(f.CreatedAt),
	}
	d.Assets = assetDTOs(f.AssetIDs, assets)
	if f.TaskID != nil {
		d.TaskID = i64s(*f.TaskID)
		d.TaskDescription = f.TaskDescription
	}
	if f.NodeID != nil {
		d.IntentID = "" // node_id is the finding node, not the intent; keep IntentID empty
	}
	return d
}

func trafficBinding(b db.FindingTrafficBinding) dto.FindingTrafficBinding {
	return dto.FindingTrafficBinding{ID: b.ID, FindingID: b.FindingID, SnapshotID: b.SnapshotID, Role: b.Role, Note: b.Note, Position: b.Position, CreatedAt: b.CreatedAt, Snapshot: dto.TrafficEvidenceSnapshot(b.Snapshot)}
}

func trafficBindings(in []db.FindingTrafficBinding) []dto.FindingTrafficBinding {
	if in == nil {
		return nil
	}
	out := make([]dto.FindingTrafficBinding, 0, len(in))
	for _, b := range in {
		out = append(out, trafficBinding(b))
	}
	return out
}
