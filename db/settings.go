package db

import (
	"context"
	"database/sql"
)

// SettingsStore borrows the shared connection for runtime configuration values.
// A sequence of setting writes is deliberately not an atomic batch.
type SettingsStore interface {
	GetSetting(string) (string, bool, error)
	SetSetting(string, string) error
	GetBool(string, bool) bool
	SetBool(string, bool) error
}

type settingsStore struct{ db *DB }

// NewSettingsStore borrows the initialized shared connection.
func NewSettingsStore() SettingsStore { return NewSettingsStoreWithDB(GetDB()) }

func NewSettingsStoreWithDB(d *DB) SettingsStore {
	if d == nil {
		return nil
	}
	return &settingsStore{db: d}
}

func (s *settingsStore) GetSetting(key string) (value string, ok bool, err error) {
	return s.getSetting(context.Background(), key)
}

func (s *settingsStore) getSetting(ctx context.Context, key string) (value string, ok bool, err error) {
	err = s.db.Core.NewSelect().Table("settings").Column("value").Where("key = ?", key).Scan(ctx, &value)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return value, true, nil
}

func (s *settingsStore) SetSetting(key, value string) error {
	return s.setSetting(context.Background(), key, value)
}

func (s *settingsStore) setSetting(ctx context.Context, key, value string) error {
	values := map[string]any{"key": key, "value": value}
	_, err := s.db.Core.NewInsert().Model(&values).Table("settings").
		On("CONFLICT (key) DO UPDATE").Set("value = EXCLUDED.value").
		Set("updated_at = now()").Exec(ctx)
	return err
}

func (s *settingsStore) GetBool(key string, def bool) bool {
	v, ok, err := s.GetSetting(key)
	if err != nil || !ok {
		return def
	}
	return v == "true" || v == "1"
}

func (s *settingsStore) SetBool(key string, val bool) error {
	if val {
		return s.SetSetting(key, "true")
	}
	return s.SetSetting(key, "false")
}

func (s *settingsStore) insertSettingIfAbsent(ctx context.Context, key, value string) (bool, error) {
	values := map[string]any{"key": key, "value": value}
	res, err := s.db.Core.NewInsert().Model(&values).Table("settings").On("CONFLICT (key) DO NOTHING").Exec(ctx)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}
