package company

import (
	"errors"
	"strings"
	"testing"

	mocks "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	apperrors "github.com/Autumn-27/artex/common/errors"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func requireKind(t *testing.T, err error, kind apperrors.Kind) {
	t.Helper()
	var app *apperrors.Error
	require.ErrorAs(t, err, &app)
	require.Equal(t, kind, app.Kind)
}

func TestCreateValidationAndPartialResults(t *testing.T) {
	store := mocks.NewMockCompanyStore(t)
	s := &service{store: store}
	_, err := s.Create(t.Context(), dto.CompanyCreate{Name: "  \t "})
	requireKind(t, err, apperrors.Invalid)
	_, err = s.Create(t.Context(), dto.CompanyCreate{Name: "Acme", Scope: []dto.CompanyScopeInput{{Value: strings.Repeat("界", db.MaxCompanyScopeRawRunes+1)}}})
	requireKind(t, err, apperrors.Invalid)
	inputs := []db.ScopeInput{{Value: "example.com"}, {Kind: "ip", Value: "bad"}}
	store.EXPECT().CreateCompanyWithScope("Acme", "logo", inputs, "api").Return(int64(7), 1, 0, 1, []string{"bad rule"}, nil).Once()
	out, err := s.Create(t.Context(), dto.CompanyCreate{Name: " \tAcme \n", Logo: "logo", Scope: []dto.CompanyScopeInput{{Value: "example.com"}, {Kind: "ip", Value: "bad"}}})
	require.NoError(t, err)
	require.Equal(t, dto.CompanyCreateResult{ID: 7, Created: true, Added: 1, Invalid: 1, Errors: []string{"bad rule"}}, out)
	store.EXPECT().CreateCompanyWithScope("Acme", "", []db.ScopeInput(nil), "api").Return(int64(0), 0, 0, 0, nil, db.ErrCompanyNameConflict).Once()
	_, err = s.Create(t.Context(), dto.CompanyCreate{Name: "Acme"})
	requireKind(t, err, apperrors.Conflict)
	require.EqualError(t, err, "企业名称已存在")
}

func TestScopeMutationAndPostCommitWarnings(t *testing.T) {
	for _, reset := range []bool{false, true} {
		for _, warningErr := range []error{nil, errors.New("warning query failed")} {
			store := mocks.NewMockCompanyStore(t)
			s := &service{store: store}
			inputs := []db.ScopeInput{{Kind: "keyword", Value: "Acme"}}
			if reset {
				store.EXPECT().UpdateScopeInputsChecked(int64(7), inputs, "manual").Return(1, 0, nil, nil).Once()
			} else {
				store.EXPECT().AddScopeInputsChecked(int64(7), inputs, "manual").Return(1, 2, 1, []string{"bad rule"}, nil).Once()
			}
			store.EXPECT().MalformedIPAssetWarning().Return("bad IP", warningErr).Once()
			out, err := s.UpdateScope(t.Context(), 7, dto.CompanyScopeUpdate{Scope: []dto.CompanyScopeInput{{Kind: "keyword", Value: "Acme"}}, Reason: "manual", Reset: reset})
			require.NoError(t, err)
			require.Equal(t, 1, out.Added)
			if reset {
				require.Zero(t, out.Skipped)
				require.Zero(t, out.Invalid)
			} else {
				require.Equal(t, 2, out.Skipped)
				require.Equal(t, 1, out.Invalid)
			}
			if warningErr == nil {
				require.Equal(t, []string{"bad IP"}, out.Warnings)
			} else {
				require.Nil(t, out.Warnings)
			}
		}
	}
	for _, tc := range []struct {
		err  error
		kind apperrors.Kind
	}{
		{db.ErrCompanyNotFound, apperrors.NotFound}, {&db.CompanyScopeValidationError{Message: "invalid replacement"}, apperrors.Invalid},
	} {
		store := mocks.NewMockCompanyStore(t)
		s := &service{store: store}
		store.EXPECT().UpdateScopeInputsChecked(int64(7), []db.ScopeInput(nil), "").Return(0, 0, nil, tc.err).Once()
		_, err := s.UpdateScope(t.Context(), 7, dto.CompanyScopeUpdate{Reset: true})
		requireKind(t, err, tc.kind)
	}
	store := mocks.NewMockCompanyStore(t)
	s := &service{store: store}
	_, err := s.UpdateScope(t.Context(), 7, dto.CompanyScopeUpdate{Scope: []dto.CompanyScopeInput{{Value: strings.Repeat("界", 1025)}}})
	requireKind(t, err, apperrors.Invalid)
	failure := errors.New("transaction failed")
	store.EXPECT().AddScopeInputsChecked(int64(7), []db.ScopeInput(nil), "").Return(0, 0, 0, nil, failure).Once()
	_, err = s.UpdateScope(t.Context(), 7, dto.CompanyScopeUpdate{})
	require.ErrorIs(t, err, failure)
}

func TestReadMappingAndFailures(t *testing.T) {
	store := mocks.NewMockCompanyStore(t)
	s := &service{store: store}
	store.EXPECT().ListCompanies().Return(nil, nil).Once()
	out, err := s.List(t.Context())
	require.NoError(t, err)
	require.Nil(t, out)
	logo := "logo"
	row := db.Company{ID: 7, Name: "Acme", NKey: "acme", Logo: &logo, CreatedAt: "created", UpdatedAt: "updated"}
	rules := []db.ScopeRule{{ID: 9, CompanyID: 7, Kind: "domain", Domain: "example.com", Raw: "example.com", Reason: "manual"}}
	store.EXPECT().ListCompanies().Return([]*db.CompanyWithScope{{Company: row, Scope: rules, AssetCount: 3}}, nil).Once()
	out, err = s.List(t.Context())
	require.NoError(t, err)
	require.Equal(t, dto.Company(row), out[0].Company)
	require.Equal(t, dto.CompanyScopeRule(rules[0]), out[0].Scope[0])
	require.Equal(t, 3, out[0].AssetCount)
	store.EXPECT().GetCompany(int64(7)).Return(&row, nil).Once()
	store.EXPECT().GetScope(int64(7)).Return([]db.ScopeRule{}, nil).Once()
	detail, err := s.Get(t.Context(), 7)
	require.NoError(t, err)
	require.NotNil(t, detail.Scope)
	require.Empty(t, detail.Scope)
	store.EXPECT().GetCompany(int64(8)).Return(nil, nil).Once()
	_, err = s.Get(t.Context(), 8)
	requireKind(t, err, apperrors.NotFound)
	failure := errors.New("read failed")
	store.EXPECT().GetCompany(int64(9)).Return(nil, failure).Once()
	_, err = s.Get(t.Context(), 9)
	require.ErrorIs(t, err, failure)
	store.EXPECT().RecomputeAttribution().Return(failure).Once()
	require.ErrorIs(t, s.Reattribute(t.Context()), failure)
}

func TestDeleteUsesRuntimeCriticalSection(t *testing.T) {
	for _, failure := range []error{nil, db.ErrCompanyNotFound, errors.New("commit failed")} {
		store := mocks.NewMockCompanyStore(t)
		inside := false
		published := false
		s := &service{store: store, runtime: companyRuntimeFunc(func(id int64, commit func() (int64, error)) (int64, error) {
			require.EqualValues(t, 7, id)
			inside = true
			n, err := commit()
			inside = false
			if err == nil {
				published = true
			}
			return n, err
		})}
		store.EXPECT().DeleteCompanyWithAssets(int64(7), true).RunAndReturn(func(int64, bool) (int64, error) { require.True(t, inside); return 3, failure }).Once()
		n, err := s.Delete(t.Context(), 7, true)
		require.Equal(t, failure == nil, published)
		if failure == nil {
			require.NoError(t, err)
			require.EqualValues(t, 3, n)
		} else if errors.Is(failure, db.ErrCompanyNotFound) {
			requireKind(t, err, apperrors.NotFound)
		} else {
			require.ErrorIs(t, err, failure)
		}
	}
}

func TestUnavailable(t *testing.T) {
	s := &service{}
	requireKind(t, s.Ready(t.Context()), apperrors.Unavailable)
	_, err := s.List(t.Context())
	requireKind(t, err, apperrors.Unavailable)
	_, err = s.Get(t.Context(), 1)
	requireKind(t, err, apperrors.Unavailable)
	_, err = s.Create(t.Context(), dto.CompanyCreate{})
	requireKind(t, err, apperrors.Unavailable)
	_, err = s.UpdateScope(t.Context(), 1, dto.CompanyScopeUpdate{})
	requireKind(t, err, apperrors.Unavailable)
	_, err = s.Delete(t.Context(), 1, true)
	requireKind(t, err, apperrors.Unavailable)
	requireKind(t, s.Reattribute(t.Context()), apperrors.Unavailable)
}

type companyRuntimeFunc func(int64, func() (int64, error)) (int64, error)

func (f companyRuntimeFunc) CommitCompanyDeletion(id int64, commit func() (int64, error)) (int64, error) {
	return f(id, commit)
}
