package db

import "context"

// FindingStore borrows the shared pool and preserves the existing atomic writes.
// Status notification registration and node mirroring remain in their original
// transactions; a PATCH with several fields remains an ordered series of writes.
type FindingStore interface {
	ListFindings(int) ([]*DBFinding, error)
	ListFindingsPage(FindingFilter, int, int) ([]*DBFinding, int, error)
	ListFindingGroups(FindingFilter, int, int) ([]FindingGroup, int, int, error)
	BuildFindingAssetTree(FindingFilter) (*FindingAssetTree, error)
	FindingMetaByNodeID(int64) (map[int64]FindingMeta, error)
	GetFinding(int64) (*DBFinding, error)
	ListFindingsForExport(FindingFilter, []int64) ([]*DBFinding, error)
	SetFindingStatusWithNotify(context.Context, int64, string) (string, bool, bool, error)
	SetFindingSeverity(int64, string) (int64, error)
	SetFindingName(int64, string) (int64, error)
	SetFindingVulnClass(int64, string) (int64, error)
	DeleteFinding(int64) (int64, error)
	ListFindingRetests(int64) ([]*FindingRetest, error)
	ListActiveFindingRetests(context.Context) ([]ActiveFindingRetest, error)
	GetFindingTraffic(context.Context, int64) (*FindingTraffic, error)
	EditFindingTraffic(context.Context, int64, int64, int64, *string, *string, bool, []int64) error
}
type findingStore struct{ *DB }

// NewFindingStore borrows the initialized shared connection.
func NewFindingStore() FindingStore {
	return NewFindingStoreWithDB(GetDB())
}

func NewFindingStoreWithDB(d *DB) FindingStore {
	if d == nil {
		return nil
	}
	return &findingStore{d}
}
