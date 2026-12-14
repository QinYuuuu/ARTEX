package db

import "context"

const authPasswordKey = "auth.password_hash"

// AuthStore borrows the shared pool and keeps first initialization atomic.
type AuthStore interface {
	PasswordHash(context.Context) (string, bool, error)
	InitializePassword(context.Context, string) (bool, error)
	SetPasswordHash(context.Context, string) error
}

type authStore struct{ settings *settingsStore }

// NewAuthStore borrows the initialized shared connection.
func NewAuthStore() AuthStore { return NewAuthStoreWithDB(GetDB()) }

func NewAuthStoreWithDB(d *DB) AuthStore {
	if d == nil {
		return nil
	}
	return &authStore{settings: &settingsStore{db: d}}
}
func (s *authStore) PasswordHash(ctx context.Context) (string, bool, error) {
	return s.settings.getSetting(ctx, authPasswordKey)
}
func (s *authStore) InitializePassword(ctx context.Context, hash string) (bool, error) {
	return s.settings.insertSettingIfAbsent(ctx, authPasswordKey, hash)
}
func (s *authStore) SetPasswordHash(ctx context.Context, hash string) error {
	return s.settings.setSetting(ctx, authPasswordKey, hash)
}
