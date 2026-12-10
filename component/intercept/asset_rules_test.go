package intercept

import (
	"database/sql"
	"errors"
	"testing"
	"time"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/db"
	legacydb "github.com/Autumn-27/artex/internal/compat/database"
	"github.com/stretchr/testify/require"
)

func TestNormalizeAssetRule(t *testing.T) {
	for _, tc := range []struct{ kind, pattern, wantErr string }{
		{"exact_domain", " EXAMPLE.test ", ""}, {"exact_url", " custom text ", ""},
		{"fuzzy_domain", " .test ", ""}, {"fuzzy_ip", " 192.0. ", ""}, {"fuzzy_url", " /path ", ""},
		{"exact_ip", " 192.0.2.1 ", ""}, {"exact_ip", " 2001:db8::1 ", ""},
		{"cidr", " 192.0.2.1/24 ", ""}, {"cidr", " 2001:db8::/32 ", ""},
		{"exact_domain", " \t ", "pattern 不能为空"}, {"wrong", " ", "pattern 不能为空"},
		{"exact_ip", " wrong ", "exact_ip 不是有效 IP 地址：wrong"},
		{"cidr", " 192.0.2.1 ", "cidr 不是有效网段（形如 192.168.0.0/16）：192.0.2.1"},
		{"wrong", "x", "kind 无效：wrong"}, {" exact_ip", "192.0.2.1", "kind 无效： exact_ip"},
	} {
		t.Run(tc.kind+tc.pattern, func(t *testing.T) {
			in := dto.AssetInterceptRuleInput{Kind: tc.kind, Pattern: tc.pattern, Note: " keep whitespace ", Enabled: true}
			out, err := NormalizeAssetRule(in)
			if tc.wantErr != "" {
				require.EqualError(t, err, tc.wantErr)
				var app *apperrors.Error
				require.ErrorAs(t, err, &app)
				require.Equal(t, apperrors.Invalid, app.Kind)
				return
			}
			require.NoError(t, err)
			require.NotEqual(t, tc.pattern, out.Pattern)
			require.Equal(t, in.Kind, out.Kind)
			require.Equal(t, in.Note, out.Note)
			require.True(t, out.Enabled)
		})
	}
}

func TestAssetRulesValuesAndEmptyList(t *testing.T) {
	store := mockdb.NewMockAssetInterceptStore(t)
	s := &assetRules{store: store}
	store.EXPECT().List(t.Context()).Return(nil, nil).Once()
	rows, err := s.ListRules(t.Context())
	require.NoError(t, err)
	require.NotNil(t, rows)
	require.Empty(t, rows)
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	row := db.AssetInterceptRule{ID: 7, Kind: "exact_domain", Pattern: "example.test", Enabled: true, Builtin: true, Note: "note", CreatedAt: now, UpdatedAt: now}
	store.EXPECT().List(t.Context()).Return([]db.AssetInterceptRule{row}, nil).Once()
	rows, err = s.ListRules(t.Context())
	require.NoError(t, err)
	require.Equal(t, []dto.AssetInterceptRule{dto.AssetInterceptRule(row)}, rows)
	input := dto.AssetInterceptRuleInput{Kind: "exact_domain", Pattern: " example.test ", Enabled: true, Note: "note"}
	want := db.AssetInterceptRule{Kind: input.Kind, Pattern: "example.test", Enabled: true, Note: "note"}
	store.EXPECT().Create(t.Context(), want).Return(row, nil).Once()
	created, err := s.CreateRule(t.Context(), input)
	require.NoError(t, err)
	require.Equal(t, dto.AssetInterceptRule(row), created)
	store.EXPECT().Update(t.Context(), int64(7), want).Return(row, nil).Once()
	updated, err := s.UpdateRule(t.Context(), 7, input)
	require.NoError(t, err)
	require.Equal(t, created, updated)
	store.EXPECT().Delete(t.Context(), int64(-2)).Return(nil).Once()
	require.NoError(t, s.DeleteRule(t.Context(), -2))
	store.EXPECT().Toggle(t.Context(), int64(0), false).Return(nil).Once()
	require.NoError(t, s.ToggleRule(t.Context(), 0, false))
}

func TestAssetRulesRejectBeforeWritingAndPreserveStoreErrors(t *testing.T) {
	store := mockdb.NewMockAssetInterceptStore(t)
	s := &assetRules{store: store}
	_, err := s.CreateRule(t.Context(), dto.AssetInterceptRuleInput{})
	require.EqualError(t, err, "pattern 不能为空")
	_, err = s.UpdateRule(t.Context(), 1, dto.AssetInterceptRuleInput{Kind: "exact_ip", Pattern: "invalid"})
	require.EqualError(t, err, "exact_ip 不是有效 IP 地址：invalid")
	failure := errors.New("query failed")
	store.EXPECT().List(t.Context()).Return(nil, failure).Once()
	_, err = s.ListRules(t.Context())
	require.ErrorIs(t, err, failure)
	in := dto.AssetInterceptRuleInput{Kind: "exact_domain", Pattern: "example.test"}
	store.EXPECT().Create(t.Context(), assetRuleRecord(in)).Return(db.AssetInterceptRule{}, failure).Once()
	_, err = s.CreateRule(t.Context(), in)
	require.ErrorIs(t, err, failure)
	store.EXPECT().Update(t.Context(), int64(1), assetRuleRecord(in)).Return(db.AssetInterceptRule{}, sql.ErrNoRows).Once()
	_, err = s.UpdateRule(t.Context(), 1, in)
	require.ErrorIs(t, err, sql.ErrNoRows)
	store.EXPECT().Delete(t.Context(), int64(1)).Return(failure).Once()
	require.ErrorIs(t, s.DeleteRule(t.Context(), 1), failure)
	store.EXPECT().Toggle(t.Context(), int64(1), true).Return(failure).Once()
	require.ErrorIs(t, s.ToggleRule(t.Context(), 1, true), failure)
}

func TestAssetRulesConstructorOnlyNeedsDatabaseBinding(t *testing.T) {
	cfg := &config.Config{RuntimeID: t.Name()}
	_, err := NewAssetRules(cfg)
	require.Error(t, err)
	cleanup, err := legacydb.Register(cfg, nil)
	require.NoError(t, err)
	t.Cleanup(cleanup)
	for range 2 {
		s, err := NewAssetRules(cfg)
		require.NoError(t, err)
		_, listErr := s.ListRules(t.Context())
		_, createErr := s.CreateRule(t.Context(), dto.AssetInterceptRuleInput{})
		_, updateErr := s.UpdateRule(t.Context(), 1, dto.AssetInterceptRuleInput{})
		for _, err := range []error{s.Ready(t.Context()), listErr, createErr, updateErr, s.DeleteRule(t.Context(), 1), s.ToggleRule(t.Context(), 1, true)} {
			var app *apperrors.Error
			require.ErrorAs(t, err, &app)
			require.Equal(t, apperrors.Unavailable, app.Kind)
			require.Equal(t, "管理后台数据源(PostgreSQL)未连接", app.Message)
		}
	}
}
