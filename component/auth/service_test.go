package auth

import (
	"errors"
	"testing"

	mocks "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	authbuilder "github.com/Autumn-27/artex/builder/auth"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

var testKey = []byte("auth-component-test-signing-key-32")

func assertError(t *testing.T, err error, kind apperrors.Kind, message string) {
	t.Helper()
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, kind, app.Kind)
	require.EqualError(t, err, message)
}

func TestReadsFailClosed(t *testing.T) {
	for _, operation := range []string{"status", "init", "login", "change"} {
		t.Run(operation, func(t *testing.T) {
			store := mocks.NewMockAuthStore(t)
			s := &service{store: store, key: testKey}
			store.On("PasswordHash", mock.Anything).Return("", false, errors.New("closed pool")).Once()
			var err error
			switch operation {
			case "status":
				var out dto.AuthStatus
				out, err = s.Status(t.Context())
				require.False(t, out.Initialized)
			case "init":
				err = s.CheckInitialization(t.Context())
			case "login":
				var out dto.AuthToken
				out, err = s.Login(t.Context(), dto.AuthLogin{Username: "ARTEX", Password: "password"})
				require.Empty(t, out.Token)
			case "change":
				err = s.ChangePassword(t.Context(), dto.AuthPasswordChange{NewPassword: "password"})
			}
			assertError(t, err, apperrors.Unavailable, errDataSourceUnavailable)
			store.AssertNotCalled(t, "InitializePassword", mock.Anything, mock.Anything)
			store.AssertNotCalled(t, "SetPasswordHash", mock.Anything, mock.Anything)
		})
	}
}

func TestInitializationChecksAndAtomicWrite(t *testing.T) {
	for _, tc := range []struct {
		name, hash string
		exists     bool
		wantErr    bool
	}{
		{"missing", "", false, false}, {"empty row", "", true, false}, {"initialized", "hash", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := mocks.NewMockAuthStore(t)
			s := &service{store: store, key: testKey}
			store.On("PasswordHash", mock.Anything).Return(tc.hash, tc.exists, nil).Once()
			err := s.CheckInitialization(t.Context())
			if tc.wantErr {
				assertError(t, err, apperrors.Forbidden, "密码已设置")
			} else {
				require.NoError(t, err)
			}
		})
	}
	for _, tc := range []struct {
		name     string
		inserted bool
		err      error
	}{
		{"first", true, nil}, {"concurrent or existing empty row", false, nil}, {"write failure", false, errors.New("closed pool")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := mocks.NewMockAuthStore(t)
			s := &service{store: store, key: testKey}
			store.On("InitializePassword", mock.Anything, mock.MatchedBy(func(hash string) bool {
				cost, err := bcrypt.Cost([]byte(hash))
				return err == nil && cost == bcrypt.DefaultCost && bcrypt.CompareHashAndPassword([]byte(hash), []byte("password")) == nil
			})).Return(tc.inserted, tc.err).Once()
			out, err := s.Initialize(t.Context(), "password")
			switch {
			case tc.err != nil:
				require.EqualError(t, err, "保存失败: closed pool")
				require.Empty(t, out.Token)
			case !tc.inserted:
				assertError(t, err, apperrors.Forbidden, "密码已设置")
				require.Empty(t, out.Token)
			default:
				require.NoError(t, err)
				require.True(t, authbuilder.Verify(out.Token, testKey))
			}
		})
	}
}

func TestPasswordValidationBeforeStore(t *testing.T) {
	store := mocks.NewMockAuthStore(t)
	s := &service{store: store, key: testKey}
	_, err := s.Initialize(t.Context(), "")
	assertError(t, err, apperrors.Invalid, "密码不能为空")
	_, err = s.Initialize(t.Context(), "short")
	assertError(t, err, apperrors.Invalid, "密码长度至少 8 位")
	err = s.ChangePassword(t.Context(), dto.AuthPasswordChange{})
	assertError(t, err, apperrors.Invalid, "新密码不能为空")
	err = s.ChangePassword(t.Context(), dto.AuthPasswordChange{NewPassword: "short"})
	assertError(t, err, apperrors.Invalid, "密码长度至少 8 位")
}

func TestLogin(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("password"), bcrypt.MinCost)
	require.NoError(t, err)
	for _, tc := range []struct {
		name, user, password, hash string
		ok                         bool
		kind                       apperrors.Kind
		message                    string
	}{
		{name: "success", user: "ARTEX", password: "password", hash: string(hash), ok: true},
		{name: "wrong username", user: "artex", kind: apperrors.Unauthorized, message: "用户名或密码错误"},
		{name: "missing", user: "ARTEX", kind: apperrors.Forbidden, message: "密码未初始化，请先设置密码"},
		{name: "empty", user: "ARTEX", ok: true, kind: apperrors.Forbidden, message: "密码未初始化，请先设置密码"},
		{name: "wrong password", user: "ARTEX", password: "wrong", hash: string(hash), ok: true, kind: apperrors.Unauthorized, message: "用户名或密码错误"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := mocks.NewMockAuthStore(t)
			s := &service{store: store, key: testKey}
			if tc.user == "ARTEX" {
				store.On("PasswordHash", mock.Anything).Return(tc.hash, tc.ok, nil).Once()
			}
			out, err := s.Login(t.Context(), dto.AuthLogin{Username: tc.user, Password: tc.password})
			if tc.message != "" {
				assertError(t, err, tc.kind, tc.message)
				require.Empty(t, out.Token)
			} else {
				require.NoError(t, err)
				require.True(t, authbuilder.Verify(out.Token, testKey))
			}
		})
	}
}

func TestChangePassword(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("old-password"), bcrypt.MinCost)
	require.NoError(t, err)
	for _, tc := range []struct {
		name, old string
		saveErr   error
	}{
		{"success", "old-password", nil}, {"wrong current password", "wrong", nil}, {"save fails", "old-password", errors.New("closed pool")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := mocks.NewMockAuthStore(t)
			s := &service{store: store, key: testKey}
			store.On("PasswordHash", mock.Anything).Return(string(hash), true, nil).Once()
			if tc.old == "old-password" {
				store.On("SetPasswordHash", mock.Anything, mock.MatchedBy(func(hash string) bool {
					return bcrypt.CompareHashAndPassword([]byte(hash), []byte("new-password")) == nil
				})).Return(tc.saveErr).Once()
			}
			err := s.ChangePassword(t.Context(), dto.AuthPasswordChange{OldPassword: tc.old, NewPassword: "new-password"})
			switch {
			case tc.old != "old-password":
				assertError(t, err, apperrors.Unauthorized, "当前密码错误")
			case tc.saveErr != nil:
				require.EqualError(t, err, "保存失败: closed pool")
			default:
				require.NoError(t, err)
			}
		})
	}
}

func TestMissingDatabase(t *testing.T) {
	s := &service{key: testKey}
	assertError(t, s.Ready(t.Context()), apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
	_, err := s.Status(t.Context())
	require.Error(t, err)
	require.Error(t, s.CheckInitialization(t.Context()))
	_, err = s.Initialize(t.Context(), "password")
	require.Error(t, err)
	_, err = s.Login(t.Context(), dto.AuthLogin{})
	require.Error(t, err)
	require.Error(t, s.ChangePassword(t.Context(), dto.AuthPasswordChange{}))
}
