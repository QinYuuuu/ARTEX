package db

// ModelRuntimeStore supplies configuration and persisted circuit-breaker state
// to the model resource owner. It borrows the application connection pool.
type ModelRuntimeStore interface {
	ActiveProfile() (*LLMProfile, error)
	ProfileByID(int64) (*LLMProfile, error)
	PoolProfiles() ([]*LLMProfile, error)
	LLMRetryPolicy() LLMRetryPolicy
	GetBool(string, bool) bool
	LoadLLMHealth() ([]LLMHealth, error)
	SaveLLMHealth(LLMHealth) error
	ClearLLMHealth(int64) error
}

type modelRuntimeStore struct{ db *DB }

func NewModelRuntimeStore() ModelRuntimeStore {
	if d := GetDB(); d != nil {
		return &modelRuntimeStore{db: d}
	}
	return nil
}

func (s *modelRuntimeStore) ActiveProfile() (*LLMProfile, error)       { return s.db.ActiveProfile() }
func (s *modelRuntimeStore) ProfileByID(id int64) (*LLMProfile, error) { return s.db.ProfileByID(id) }
func (s *modelRuntimeStore) PoolProfiles() ([]*LLMProfile, error)      { return s.db.PoolProfiles() }
func (s *modelRuntimeStore) LLMRetryPolicy() LLMRetryPolicy            { return s.db.LLMRetryPolicy() }
func (s *modelRuntimeStore) GetBool(key string, fallback bool) bool {
	return s.db.GetBool(key, fallback)
}
func (s *modelRuntimeStore) LoadLLMHealth() ([]LLMHealth, error) { return s.db.LoadLLMHealth() }
func (s *modelRuntimeStore) SaveLLMHealth(h LLMHealth) error     { return s.db.SaveLLMHealth(h) }
func (s *modelRuntimeStore) ClearLLMHealth(id int64) error       { return s.db.ClearLLMHealth(id) }
