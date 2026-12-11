package db

import "context"

// FindingRetestStore borrows the shared pool for the reads and the atomic
// snapshot transaction that starts a retest. Tool/agent lookups stay here so the
// component only sees business records, never queries.
type FindingRetestStore interface {
	GetFinding(int64) (*DBFinding, error)
	GetAgentByKey(string) (*Agent, error)
	GetTool(string) (*Tool, error)
	CreateFindingRetest(context.Context, int64, string) (*FindingRetest, *Conversation, bool, error)
	RecoverInterruptedRetests(context.Context) error
}

type findingRetestStore struct{ *DB }

func NewFindingRetestStore() FindingRetestStore {
	return NewFindingRetestStoreWithDB(GetDB())
}

func NewFindingRetestStoreWithDB(d *DB) FindingRetestStore {
	if d == nil {
		return nil
	}
	return &findingRetestStore{d}
}

func (s *findingRetestStore) RecoverInterruptedRetests(ctx context.Context) error {
	_, err := s.Core.NewUpdate().Table("finding_retests").
		Set("status = ?", "stopped").
		Set("error = ?", "服务重启，复测已中断，请重新发起").
		Set("finished_at = now()").
		Where("status IN (?, ?)", "pending", "running").Exec(ctx)
	return err
}
