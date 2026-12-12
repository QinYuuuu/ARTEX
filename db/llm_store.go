package db

import "context"

// LLMStore owns model management persistence. Profile deletion retains the
// existing reference locks and transaction; all operations use the owner's pool.
type LLMStore interface {
	ListProfiles() ([]*LLMProfile, error)
	ProfileByID(id int64) (*LLMProfile, error)
	ActiveProfile() (*LLMProfile, error)
	SaveProfile(p *LLMProfile) (int64, error)
	SetActiveProfile(id int64) error
	DeleteProfileContext(ctx context.Context, id int64) error
	LLMRetryPolicy() LLMRetryPolicy
	SetLLMRetryPolicy(p LLMRetryPolicy) error
	ListLLMRecords(model, session, task string, page, size int) ([]LLMRecord, int, error)
	LLMTasks() ([]LLMTask, error)
	DeleteLLMRecords(task string) (int64, error)
	GetLLMRecord(id int64) (*LLMRecord, error)
	TokenByModel(task string) ([]ModelTokenStat, error)
}

type llmStore struct{ db *DB }

// NewLLMStore borrows the initialized shared connection.
func NewLLMStore() LLMStore { return GetDB().LLM() }

func (d *DB) LLM() LLMStore {
	if d == nil {
		return nil
	}
	return &llmStore{db: d}
}

func (s *llmStore) ListProfiles() ([]*LLMProfile, error) { return s.db.ListProfiles() }

func (s *llmStore) ProfileByID(id int64) (*LLMProfile, error) { return s.db.ProfileByID(id) }

func (s *llmStore) ActiveProfile() (*LLMProfile, error) { return s.db.ActiveProfile() }

func (s *llmStore) SaveProfile(p *LLMProfile) (int64, error) { return s.db.SaveProfile(p) }

func (s *llmStore) SetActiveProfile(id int64) error { return s.db.SetActiveProfile(id) }

func (s *llmStore) DeleteProfileContext(ctx context.Context, id int64) error {
	return s.db.DeleteProfileContext(ctx, id)
}

func (s *llmStore) LLMRetryPolicy() LLMRetryPolicy { return s.db.LLMRetryPolicy() }

func (s *llmStore) SetLLMRetryPolicy(p LLMRetryPolicy) error { return s.db.SetLLMRetryPolicy(p) }

func (s *llmStore) ListLLMRecords(model, session, task string, page, size int) ([]LLMRecord, int, error) {
	return s.db.ListLLMRecords(model, session, task, page, size)
}

func (s *llmStore) LLMTasks() ([]LLMTask, error) { return s.db.LLMTasks() }

func (s *llmStore) DeleteLLMRecords(task string) (int64, error) { return s.db.DeleteLLMRecords(task) }

func (s *llmStore) GetLLMRecord(id int64) (*LLMRecord, error) { return s.db.GetLLMRecord(id) }

func (s *llmStore) TokenByModel(task string) ([]ModelTokenStat, error) {
	return s.db.TokenByModel(task)
}
