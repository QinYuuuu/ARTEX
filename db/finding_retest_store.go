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
}

type findingRetestStore struct{ *DB }

func NewFindingRetestStoreWithDB(d *DB) FindingRetestStore {
	if d == nil {
		return nil
	}
	return &findingRetestStore{d}
}
