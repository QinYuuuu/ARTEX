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
	ActiveProfile() (*LLMProfile, error)
}

type settingsStore struct{ db *DB }

// ActiveProfile reads the credentials borrowed by the DeepSeek search check.
func (s *settingsStore) ActiveProfile() (*LLMProfile, error) {
	return NewLLMStoreWithDB(s.db).ActiveProfile()
}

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

// GetSetting returns the stored value and ok=false when the key is unset.
// These DB methods retain compatibility for callers not yet migrated to a Store.
func (d *DB) GetSetting(key string) (value string, ok bool, err error) {
	return NewSettingsStoreWithDB(d).GetSetting(key)
}

// SetSetting upserts a setting value.
func (d *DB) SetSetting(key, value string) error {
	return NewSettingsStoreWithDB(d).SetSetting(key, value)
}

// InsertSettingIfAbsent 只在 key 尚未存在时写入，已存在则原样保留并返回 inserted=false。
// 给 auth.password_hash 这类"只允许首次设置"的键用：判定落在数据库的主键约束上，
// 调用方先 GetSetting 再写的那种检查就只是快速失败路径——读出错或并发撞车时，
// 已有的值也不会被 ON CONFLICT DO UPDATE 顺手覆盖掉。
func (d *DB) InsertSettingIfAbsent(key, value string) (inserted bool, err error) {
	return (&settingsStore{db: d}).insertSettingIfAbsent(context.Background(), key, value)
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

// GetBool returns true for "true"/"1", false for other stored values, or def
// when the key is missing or cannot be read.
func (d *DB) GetBool(key string, def bool) bool {
	return NewSettingsStoreWithDB(d).GetBool(key, def)
}

// SetBool stores a boolean setting as "true"/"false".
func (d *DB) SetBool(key string, val bool) error {
	return NewSettingsStoreWithDB(d).SetBool(key, val)
}
