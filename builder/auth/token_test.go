package auth

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

func TestSigningAndVerificationCompatibility(t *testing.T) {
	key := []byte("jwt-test-signing-key-for-unit-tests")
	token, err := Sign(key)
	require.NoError(t, err)
	require.True(t, Verify(token, key))
	claims := &jwt.RegisteredClaims{}
	_, err = jwt.ParseWithClaims(token, claims, func(*jwt.Token) (any, error) { return key, nil })
	require.NoError(t, err)
	require.Equal(t, "ARTEX", claims.Subject)
	require.InDelta(t, (7 * 24 * time.Hour).Seconds(), claims.ExpiresAt.Sub(claims.IssuedAt.Time).Seconds(), 1)
	require.False(t, Verify(token, []byte("other-key")))
	require.False(t, Verify("", key))
	require.False(t, Verify("invalid", key))
	expired, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{ExpiresAt: jwt.NewNumericDate(time.Now().Add(-time.Hour))}).SignedString(key)
	require.NoError(t, err)
	require.False(t, Verify(expired, key))
	// Preserve existing acceptance of other HMAC methods during this relocation.
	for _, method := range []*jwt.SigningMethodHMAC{jwt.SigningMethodHS384, jwt.SigningMethodHS512} {
		legacy, err := jwt.NewWithClaims(method, jwt.RegisteredClaims{}).SignedString(key)
		require.NoError(t, err)
		require.True(t, Verify(legacy, key))
	}
	unsigned, err := jwt.NewWithClaims(jwt.SigningMethodNone, jwt.RegisteredClaims{}).SignedString(jwt.UnsafeAllowNoneSignatureType)
	require.NoError(t, err)
	require.False(t, Verify(unsigned, key))
}

func TestKeyPersistenceAndLegacyMigration(t *testing.T) {
	t.Run("first run and reuse", func(t *testing.T) {
		dir, data := t.TempDir(), t.TempDir()
		key, err := LoadOrCreateKey(dir, data)
		require.NoError(t, err)
		require.Len(t, key, 32)
		again, err := LoadOrCreateKey(dir, data)
		require.NoError(t, err)
		require.Equal(t, key, again)
		_, err = os.Stat(filepath.Join(data, "jwt.key"))
		require.True(t, os.IsNotExist(err))
		info, err := os.Stat(filepath.Join(dir, "jwt.key"))
		require.NoError(t, err)
		if runtime.GOOS != "windows" {
			require.Equal(t, os.FileMode(0600), info.Mode().Perm())
		}
	})
	t.Run("legacy sessions survive migration", func(t *testing.T) {
		dir, data := t.TempDir(), t.TempDir()
		key := []byte("legacy-jwt-signing-key-32-bytes-long")
		require.NoError(t, os.WriteFile(filepath.Join(data, "jwt.key"), append(key, '\n'), 0600))
		token, err := Sign(key)
		require.NoError(t, err)
		migrated, err := LoadOrCreateKey(dir, data)
		require.NoError(t, err)
		require.Equal(t, key, migrated)
		require.True(t, Verify(token, migrated))
		_, err = os.Stat(filepath.Join(data, "jwt.key"))
		require.True(t, os.IsNotExist(err))
	})
	t.Run("existing key takes precedence", func(t *testing.T) {
		dir, data := t.TempDir(), t.TempDir()
		key := []byte("current-jwt-signing-key-32-bytes-long")
		require.NoError(t, os.WriteFile(filepath.Join(dir, "jwt.key"), key, 0600))
		require.NoError(t, os.WriteFile(filepath.Join(data, "jwt.key"), []byte("legacy-jwt-signing-key-32-bytes-long"), 0600))
		got, err := LoadOrCreateKey(dir, data)
		require.NoError(t, err)
		require.Equal(t, key, got)
	})
	t.Run("invalid key is regenerated", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "jwt.key"), []byte("short"), 0600))
		got, err := LoadOrCreateKey(dir, dir)
		require.NoError(t, err)
		require.Len(t, got, 32)
	})
	t.Run("write failure", func(t *testing.T) {
		_, err := LoadOrCreateKey(filepath.Join(t.TempDir(), "missing"), t.TempDir())
		require.ErrorContains(t, err, "write jwt key")
	})
}
