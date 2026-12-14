package assetscope

import (
	"errors"
	"testing"

	dbmock "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

// TestStripHostPort covers the ip:port / [ipv6]:port stripping used by the
// ip/cidr scope path so a target like "10.0.188.136:3000" no longer 404s.
func TestStripHostPort(t *testing.T) {
	cases := []struct{ in, want string }{
		{"10.0.188.136:3000", "10.0.188.136"},       // the reported IP case
		{"10.0.188.136", "10.0.188.136"},            // bare IPv4 unchanged
		{"[2001:db8::1]:8080", "2001:db8::1"},       // bracketed IPv6 + port
		{"2001:db8::1", "2001:db8::1"},              // bare IPv6 unchanged (has colons)
		{" 1.2.3.4:80 ", "1.2.3.4"},                 // trims surrounding space
		{"example.com:443", "example.com"},          // domain + port → bare host
		{"api.example.com:8080", "api.example.com"}, // subdomain + port
		{"example.com", "example.com"},              // bare domain unchanged
	}
	for _, c := range cases {
		if got := stripHostPort(c.in); got != c.want {
			t.Errorf("stripHostPort(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestAutoScopeUsesOnlyExplicitAsset(t *testing.T) {
	require.Equal(t, dto.TaskScope{TaskID: 7, Kind: "root_domain", Domain: "example.com"},
		Auto(7, "root_domain", "Example.COM.", "", ""))
	require.Equal(t, dto.TaskScope{TaskID: 7, Kind: "subdomain", Domain: "api.example.com"},
		Auto(7, "service", "", "https://API.Example.com:443/path", "192.0.2.1"))
	require.Equal(t, dto.TaskScope{TaskID: 7, Kind: "ip", Net: "2001:db8::1/128"},
		Auto(7, "endpoint", "", "https://[2001:db8::1]/", "2001:db8::1"))
	require.Zero(t, Auto(0, "ip", "", "", "192.0.2.1"))
	require.Zero(t, Auto(7, "service", "", "https://192.0.2.1/", ""))
	require.Zero(t, Auto(7, "unknown", "example.com", "", "192.0.2.1"))
}

func TestAddTaskCompanyByNameOrID(t *testing.T) {
	assets := dbmock.NewMockAssetStore(t)
	companies := dbmock.NewMockCompanyStore(t)
	scopes := dbmock.NewMockTaskScopeStore(t)
	company := &db.Company{ID: 42, Name: "Acme"}
	assets.EXPECT().Companies().Return(companies).Times(3)
	companies.EXPECT().GetCompanyByName("Acme").Return(company, nil).Once()
	companies.EXPECT().GetCompany(int64(42)).Return(company, nil).Once()
	companies.EXPECT().GetCompanyByName("missing").Return(nil, nil).Once()
	want := dto.TaskScope{TaskID: 7, Kind: "company", CompanyID: &company.ID, Source: "agent", Reason: "test"}
	assets.EXPECT().TaskScopes().Return(scopes).Twice()
	scopes.EXPECT().Upsert(t.Context(), want).Return(true, nil).Once()
	scopes.EXPECT().Upsert(t.Context(), want).Return(false, nil).Once()
	for _, value := range []string{" Acme ", "42"} {
		got, err := AddTask(t.Context(), assets, 7, dto.TaskScopeAddInput{Kind: "company", Value: value, Reason: "test"}, "")
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	_, err := AddTask(t.Context(), assets, 7, dto.TaskScopeAddInput{Kind: "company", Value: "missing"}, "manual")
	require.ErrorContains(t, err, "company 不存在: missing")
}

func TestAddTaskValidatesBeforeWriteAndReturnsStoreError(t *testing.T) {
	assets := dbmock.NewMockAssetStore(t)
	scopes := dbmock.NewMockTaskScopeStore(t)
	_, err := AddTask(t.Context(), assets, 7, dto.TaskScopeAddInput{Kind: "ip", Value: "bad"}, "manual")
	require.EqualError(t, err, "无效 ip/cidr: bad")

	failure := errors.New("write failed")
	want := dto.TaskScope{TaskID: 7, Kind: "ip", Net: "192.0.2.1/32", Source: "manual"}
	assets.EXPECT().TaskScopes().Return(scopes).Once()
	scopes.EXPECT().Upsert(t.Context(), want).Return(false, failure).Once()
	_, err = AddTask(t.Context(), assets, 7, dto.TaskScopeAddInput{Kind: "cidr", Value: "192.0.2.1:443"}, "manual")
	require.ErrorIs(t, err, failure)
}
