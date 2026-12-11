// Package findingevidence adapts legacy Agent/archive records to component values.
// It owns no business rules, transactions, workers or shared resources.
package findingevidence

import (
	"context"
	"os"
	"path/filepath"
	"time"

	files "github.com/Autumn-27/artex/builder/file/finding"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/component/exploration"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
)

type Store struct {
	service component.FindingEvidence
	bodies  files.Store
	err     error
}

// New retains initialization failures for legacy callers whose factory cannot
// return an error. Every metadata operation reports that failure.
func New(cfg *config.Config, dataDir string) *Store {
	service, err := exploration.NewFindingEvidence(cfg, dataDir)
	return &Store{service: service, bodies: files.New(filepath.Join(dataDir, "evidence")), err: err}
}
func Unavailable(err error) *Store { return &Store{err: err} }

func refs(in []db.TrafficRef) []dto.TrafficRef {
	out := make([]dto.TrafficRef, len(in))
	for i, v := range in {
		out[i] = dto.TrafficRef(v)
	}
	return out
}
func snapshots(in []db.TrafficEvidenceSnapshot) []dto.TrafficEvidenceSnapshot {
	out := make([]dto.TrafficEvidenceSnapshot, len(in))
	for i, v := range in {
		out[i] = dto.TrafficEvidenceSnapshot(v)
	}
	return out
}
func binding(in dto.FindingTrafficBinding) db.FindingTrafficBinding {
	return db.FindingTrafficBinding{ID: in.ID, FindingID: in.FindingID, SnapshotID: in.SnapshotID, Role: in.Role, Note: in.Note, Position: in.Position, CreatedAt: in.CreatedAt, Snapshot: db.TrafficEvidenceSnapshot(in.Snapshot)}
}
func traffic(in *dto.FindingTraffic) *db.FindingTraffic {
	if in == nil {
		return nil
	}
	out := &db.FindingTraffic{FindingID: in.FindingID, Version: in.Version, ReportVersion: in.ReportVersion}
	if in.Bindings != nil {
		out.Bindings = make([]db.FindingTrafficBinding, len(in.Bindings))
		for i, v := range in.Bindings {
			out.Bindings[i] = binding(v)
		}
	}
	return out
}
func (s *Store) Record(ctx context.Context, in db.RecordFindingInput, r []db.TrafficRef) (*db.RecordedFinding, error) {
	if s.err != nil {
		return nil, s.err
	}
	out, err := s.service.Record(ctx, dto.RecordFindingInput(in), refs(r))
	if err != nil {
		return nil, err
	}
	return &db.RecordedFinding{FindingID: out.FindingID, NodeID: out.NodeID, Traffic: traffic(out.Traffic)}, nil
}
func (s *Store) Bind(ctx context.Context, id int64, r []db.TrafficRef) (*db.FindingTraffic, error) {
	if s.err != nil {
		return nil, s.err
	}
	out, err := s.service.Bind(ctx, id, refs(r))
	return traffic(out), err
}
func (s *Store) WithBinding(ctx context.Context, id, bid int64, fn func(db.FindingTrafficBinding) error) error {
	if s.err != nil {
		return s.err
	}
	return s.service.WithBinding(ctx, id, bid, func(b dto.FindingTrafficBinding) error { return fn(binding(b)) })
}
func (s *Store) OpenBody(snapshot db.TrafficEvidenceSnapshot, side string) (*os.File, int64, error) {
	if s.err != nil {
		return nil, 0, s.err
	}
	return s.bodies.OpenBody(snapshot, side)
}
func (s *Store) CopySnapshots(ctx context.Context, in []db.TrafficEvidenceSnapshot, dest string) error {
	if s.err != nil {
		return s.err
	}
	return s.service.CopySnapshots(ctx, snapshots(in), dest)
}
func (s *Store) WithInstalledSnapshots(ctx context.Context, in []db.TrafficEvidenceSnapshot, source string, restore func() error) error {
	if s.err != nil {
		return s.err
	}
	return s.service.WithInstalledSnapshots(ctx, snapshots(in), source, restore)
}
func (s *Store) Collect(ctx context.Context, now time.Time) error {
	if s.err != nil {
		return s.err
	}
	return s.service.Collect(ctx, now)
}

func (s *Store) Preview(snapshot db.TrafficEvidenceSnapshot, side string, offset, length int64) (dto.FindingEvidencePreview, error) {
	if s.err != nil {
		return dto.FindingEvidencePreview{}, s.err
	}
	return s.bodies.Preview(snapshot, side, offset, length)
}
