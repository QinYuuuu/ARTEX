package taskarchive

import (
	"context"
	"errors"

	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
)

func (w *worker) copySnapshots(ctx context.Context, snapshots []dto.TrafficEvidenceSnapshot, dest string) error {
	return w.metadata.WithLock(ctx, func() error { return w.bodies.CopySnapshots(snapshots, dest) })
}

// withInstalledSnapshots pins bodies until metadata restoration ends.
// restore must not acquire another evidence advisory lock.
func (w *worker) withInstalledSnapshots(ctx context.Context, snapshots []dto.TrafficEvidenceSnapshot, source string, restore func() error) error {
	return w.metadata.WithLock(ctx, func() error {
		for _, v := range snapshots {
			if v.ID != db.TrafficSnapshotID(v) {
				return errors.New("归档证据快照元数据哈希不匹配")
			}
			if err := w.bodies.InstallSnapshots([]dto.TrafficEvidenceSnapshot{v}, source); err != nil {
				return err
			}
		}
		return restore()
	})
}
