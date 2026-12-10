// Package auth owns administrator password validation and authentication use cases.
package auth

import (
	"context"
	"fmt"
	authbuilder "github.com/Autumn-27/artex/builder/auth"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/component"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
	"golang.org/x/crypto/bcrypt"
	"unicode/utf8"
)

const (
	minPasswordRunes         = 8
	maxPasswordBytes         = 72
	errDataSourceUnavailable = "数据源暂时不可用，请稍后重试"
)

type service struct {
	store db.AuthStore
	key   []byte
}

var _ component.Auth = (*service)(nil)

func New(cfg *config.Config, key []byte) (component.Auth, error) {
	pg, err := legacydb.Get(cfg)
	if err != nil {
		return nil, err
	}
	return &service{store: pg.Auth(), key: append([]byte(nil), key...)}, nil
}
func (s *service) Ready(context.Context) error {
	if s.store == nil {
		return apperrors.New(apperrors.Unavailable, "管理后台数据源(PostgreSQL)未连接")
	}
	return nil
}
func validatePassword(pw string) string {
	if utf8.RuneCountInString(pw) < minPasswordRunes {
		return fmt.Sprintf("密码长度至少 %d 位", minPasswordRunes)
	}
	if len(pw) > maxPasswordBytes {
		return fmt.Sprintf("密码长度不能超过 %d 字节", maxPasswordBytes)
	}
	return ""
}
func (s *service) Status(ctx context.Context) (dto.AuthStatus, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.AuthStatus{}, err
	}
	hash, _, err := s.store.PasswordHash(ctx)
	if err != nil {
		return dto.AuthStatus{}, apperrors.New(apperrors.Unavailable, errDataSourceUnavailable)
	}
	return dto.AuthStatus{Initialized: hash != ""}, nil
}
func (s *service) CheckInitialization(ctx context.Context) error {
	status, err := s.Status(ctx)
	if err != nil {
		return err
	}
	if status.Initialized {
		return apperrors.New(apperrors.Forbidden, "密码已设置")
	}
	return nil
}
func (s *service) token() (dto.AuthToken, error) {
	token, err := authbuilder.Sign(s.key)
	if err != nil {
		return dto.AuthToken{}, fmt.Errorf("token 生成失败")
	}
	return dto.AuthToken{Token: token}, nil
}
func (s *service) Initialize(ctx context.Context, password string) (dto.AuthToken, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.AuthToken{}, err
	}
	if password == "" {
		return dto.AuthToken{}, apperrors.New(apperrors.Invalid, "密码不能为空")
	}
	if msg := validatePassword(password); msg != "" {
		return dto.AuthToken{}, apperrors.New(apperrors.Invalid, msg)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return dto.AuthToken{}, fmt.Errorf("密码加密失败")
	}
	// The unique settings key is the final authority, including an existing empty row.
	inserted, err := s.store.InitializePassword(ctx, string(hash))
	if err != nil {
		return dto.AuthToken{}, fmt.Errorf("保存失败: %s", err)
	}
	if !inserted {
		return dto.AuthToken{}, apperrors.New(apperrors.Forbidden, "密码已设置")
	}
	return s.token()
}
func (s *service) passwordHash(ctx context.Context) (string, error) {
	hash, ok, err := s.store.PasswordHash(ctx)
	if err != nil {
		return "", apperrors.New(apperrors.Unavailable, errDataSourceUnavailable)
	}
	if !ok || hash == "" {
		return "", apperrors.New(apperrors.Forbidden, "密码未初始化，请先设置密码")
	}
	return hash, nil
}
func (s *service) Login(ctx context.Context, in dto.AuthLogin) (dto.AuthToken, error) {
	if err := s.Ready(ctx); err != nil {
		return dto.AuthToken{}, err
	}
	if in.Username != "ARTEX" {
		return dto.AuthToken{}, apperrors.New(apperrors.Unauthorized, "用户名或密码错误")
	}
	hash, err := s.passwordHash(ctx)
	if err != nil {
		return dto.AuthToken{}, err
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(in.Password)) != nil {
		return dto.AuthToken{}, apperrors.New(apperrors.Unauthorized, "用户名或密码错误")
	}
	return s.token()
}

// ChangePassword requires the API to establish the administrator's identity first.
func (s *service) ChangePassword(ctx context.Context, in dto.AuthPasswordChange) error {
	if err := s.Ready(ctx); err != nil {
		return err
	}
	if in.NewPassword == "" {
		return apperrors.New(apperrors.Invalid, "新密码不能为空")
	}
	if msg := validatePassword(in.NewPassword); msg != "" {
		return apperrors.New(apperrors.Invalid, msg)
	}
	hash, err := s.passwordHash(ctx)
	if err != nil {
		return err
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(in.OldPassword)) != nil {
		return apperrors.New(apperrors.Unauthorized, "当前密码错误")
	}
	newHash, err := bcrypt.GenerateFromPassword([]byte(in.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("密码加密失败")
	}
	if err := s.store.SetPasswordHash(ctx, string(newHash)); err != nil {
		return fmt.Errorf("保存失败: %s", err)
	}
	return nil
}
