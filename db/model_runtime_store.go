package db

import (
	"context"
	"time"
)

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

// LLM failover health: one row per profile tracking its circuit-breaker state.
// The authoritative copy lives in memory (llmpool.Registry); this table only
// survives a restart so a cooling-off window isn't silently reset by one.

// LLMHealth is one profile's circuit-breaker state.
type LLMHealth struct {
	ProfileID int64      `json:"profile_id"`
	Fails     int        `json:"fails"`      // consecutive failures; cleared on success
	Trips     int        `json:"trips"`      // total trips, drives the backoff ladder
	OpenUntil *time.Time `json:"open_until"` // nil/past = closed (healthy)
	LastError string     `json:"last_error"`
	LastAt    time.Time  `json:"last_at"`
}

// LoadLLMHealth returns the profiles still in an UNEXPIRED cooling-off window.
// Expired rows are deliberately skipped: after a restart a profile that has
// finished cooling should be treated as healthy again and re-probed on its next
// call, not resurrected as broken.
func (s *modelRuntimeStore) LoadLLMHealth() ([]LLMHealth, error) {
	var out []LLMHealth
	err := s.db.Core.NewSelect().Table("llm_profile_health").
		Column("profile_id", "fails", "trips", "open_until", "last_error", "last_at").
		Where("open_until > now()").Scan(context.Background(), &out)
	return out, err
}

func (s *modelRuntimeStore) SaveLLMHealth(h LLMHealth) error {
	_, err := s.db.Core.NewInsert().Model(&h).ModelTableExpr("llm_profile_health").
		Value("last_at", "now()").On("CONFLICT (profile_id) DO UPDATE").
		Set("fails = EXCLUDED.fails").Set("trips = EXCLUDED.trips").
		Set("open_until = EXCLUDED.open_until").Set("last_error = EXCLUDED.last_error").
		Set("last_at = EXCLUDED.last_at").Err(postgresTextError(h.LastError)).Exec(context.Background())
	return err
}

func (s *modelRuntimeStore) ClearLLMHealth(profileID int64) error {
	_, err := s.db.Core.NewDelete().Table("llm_profile_health").Where("profile_id = ?", profileID).Exec(context.Background())
	return err
}
