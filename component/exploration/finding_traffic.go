package exploration

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/Autumn-27/artex/builder/store/findingevidence"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
)

func evidenceError(err error) error {
	if err == nil {
		return nil
	}
	kind := apperrors.Unprocessable
	if errors.Is(err, db.ErrEvidenceConflict) || errors.Is(err, db.ErrTaskArchiveState) {
		kind = apperrors.Conflict
	}
	if errors.Is(err, db.ErrFindingNotFound) || errors.Is(err, db.ErrEvidenceNotFound) {
		kind = apperrors.NotFound
	}
	return apperrors.New(kind, err.Error())
}

func (s *service) FindingTrafficAccess(ctx context.Context, id int64, contextTask string, write bool) error {
	if id <= 0 {
		return apperrors.New(apperrors.Invalid, "invalid finding id")
	}
	row, err := s.finding(id)
	if err != nil {
		return err
	}
	if contextTask != "" {
		task, ok := s.runtime.ResolveTask(contextTask)
		if !ok {
			return apperrors.New(apperrors.NotFound, "context task not found")
		}
		_, inherited, allowed := findingProvenance(task, row.TaskID)
		if !allowed {
			return apperrors.New(apperrors.NotFound, "finding not available in task context")
		}
		if write && inherited {
			return apperrors.New(apperrors.Forbidden, "继承漏洞只读，请在来源任务中修改")
		}
	}
	return nil
}

func trafficSummary(in *db.FindingTraffic) dto.FindingTraffic {
	out := dto.FindingTraffic{FindingID: in.FindingID, Version: in.Version, ReportVersion: in.ReportVersion, Bindings: []dto.FindingTrafficBinding{}}
	for _, b := range in.Bindings {
		row := trafficBinding(b)
		row.Snapshot.ReqHead = ""
		row.Snapshot.RespHead = ""
		out.Bindings = append(out.Bindings, row)
	}
	return out
}

func (s *service) FindingTraffic(ctx context.Context, id int64) (dto.FindingTraffic, error) {
	row, err := s.findings.GetFindingTraffic(ctx, id)
	if err != nil {
		return dto.FindingTraffic{}, evidenceError(err)
	}
	return trafficSummary(row), nil
}

func (s *service) BindFindingTraffic(ctx context.Context, id int64, refs []dto.TrafficRef) (dto.FindingTraffic, error) {
	if len(refs) == 0 {
		return dto.FindingTraffic{}, apperrors.New(apperrors.Invalid, "请选择流量")
	}
	rows := make([]db.TrafficRef, 0, len(refs))
	for _, ref := range refs {
		rows = append(rows, db.TrafficRef(ref))
	}
	store, err := s.bindingEvidence()
	if err != nil {
		return dto.FindingTraffic{}, evidenceError(err)
	}
	out, err := store.Bind(ctx, id, rows)
	if err != nil {
		return dto.FindingTraffic{}, evidenceError(err)
	}
	return trafficSummary(out), nil
}

func (s *service) EditFindingTraffic(ctx context.Context, in dto.FindingTrafficEdit) error {
	return evidenceError(s.findings.EditFindingTraffic(ctx, in.FindingID, in.BindingID, in.Version, in.Role, in.Note, in.Delete, in.Order))
}

func (s *service) FindingTrafficDetail(ctx context.Context, id, bid int64) (dto.FindingTrafficDetail, error) {
	var out dto.FindingTrafficDetail
	err := s.evidence.WithBinding(ctx, id, bid, func(b db.FindingTrafficBinding) error {
		req, err := findingevidence.ReadPreview(s.evidence, b.Snapshot, "request", 0, 8192)
		if err != nil {
			return err
		}
		resp, err := findingevidence.ReadPreview(s.evidence, b.Snapshot, "response", 0, 8192)
		if err != nil {
			return err
		}
		out = dto.FindingTrafficDetail{Binding: trafficBinding(b), Request: req, Response: resp}
		return nil
	})
	return out, evidenceError(err)
}

func (s *service) FindingTrafficBinding(ctx context.Context, id, bid int64) (dto.FindingTrafficBinding, error) {
	b, err := s.evidence.Binding(ctx, id, bid)
	if err != nil {
		return dto.FindingTrafficBinding{}, evidenceError(err)
	}
	return trafficBinding(b), nil
}

func (s *service) FindingTrafficPreview(ctx context.Context, snapshot dto.TrafficEvidenceSnapshot, side string, offset, length int64) (dto.FindingEvidencePreview, error) {
	out, err := findingevidence.ReadPreview(s.evidence, db.TrafficEvidenceSnapshot(snapshot), side, offset, length)
	return out, evidenceError(err)
}

func (s *service) FindingTrafficDownload(ctx context.Context, binding dto.FindingTrafficBinding, side string) (dto.FindingDownload, error) {
	var out dto.FindingDownload
	file, size, err := s.evidence.OpenBody(db.TrafficEvidenceSnapshot(binding.Snapshot), side)
	if err != nil {
		return out, evidenceError(err)
	}
	out = dto.FindingDownload{ID: s.downloads.Open(ctx, file, nil), Filename: fmt.Sprintf("evidence-%d-%s.bin", binding.ID, side), ContentType: "application/octet-stream", Size: size}
	return out, nil
}

type evidenceStore interface {
	OpenBody(db.TrafficEvidenceSnapshot, string) (*os.File, int64, error)
	StageFindingsExport(context.Context, []*db.DBFinding, string, bool) error
	WithBinding(context.Context, int64, int64, func(db.FindingTrafficBinding) error) error
	Binding(context.Context, int64, int64) (db.FindingTrafficBinding, error)
}
type evidenceBinder interface {
	Bind(context.Context, int64, []db.TrafficRef) (*db.FindingTraffic, error)
}
