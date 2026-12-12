package task

import "github.com/Autumn-27/artex/config"

// ArchiveSignal coalesces wakeups for one application's archive worker.
// The durable queue remains the source of truth.
type ArchiveSignal struct {
	wake chan struct{}
}

func (s *ArchiveSignal) NotifyWorker() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *ArchiveSignal) Wake() <-chan struct{} { return s.wake }

// LookupArchives pairs the live task registry with the worker for this binding.
// Applications sharing task membership still have independent workers.
func LookupArchives(cfg *config.Config) (TaskRegistry, *ArchiveSignal, error) {
	b, err := lookupBinding(cfg)
	if err != nil {
		return nil, nil, err
	}
	return b.queries.registry, &b.archives, nil
}
