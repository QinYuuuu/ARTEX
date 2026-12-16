package assetgate

import (
	"errors"
	"testing"

	mockdb "github.com/Autumn-27/artex/_mocks/github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/common/dto"
	"github.com/Autumn-27/artex/db"
	"github.com/stretchr/testify/require"
)

func TestCheckAssetsInterceptOrderAndReasons(t *testing.T) {
	global := mockdb.NewMockAssetInterceptStore(t)
	assets := mockdb.NewMockAssetStore(t)
	s := service{global: global, assets: assets}
	global.EXPECT().List(t.Context()).Return([]db.AssetInterceptRule{
		{Enabled: true, Kind: "exact_domain", Pattern: "example.test", Note: " global "},
	}, nil).Once()
	assets.EXPECT().ListTaskInterceptRules(int64(7)).Return([]db.AssetInterceptRule{
		{Enabled: true, Action: "allow", Kind: "fuzzy_domain", Pattern: ".test"},
		{Enabled: true, Action: "block", Kind: "exact_domain", Pattern: "blocked.test"},
	}, nil).Once()
	ids := []int64{1, 2, 3, 4}
	assets.EXPECT().GetByIDs(ids).Return([]*db.Asset{
		{ID: 4, Type: "subdomain", Domain: "blocked.test", RootDomain: "example.test"},
		{ID: 2, Type: "service", URL: "https://allowed.test/"},
		{ID: 3, Type: "ip", IP: "192.0.2.1", BoundDomains: []string{"blocked.test"}},
		{ID: 1, Type: "app"},
	}, nil).Once()
	hits, err := s.CheckAssetsIntercept(t.Context(), 7, ids)
	require.NoError(t, err)
	require.Equal(t, []string{
		"资产#4[subdomain] blocked.test → 命中资产拦截规则 [域名(全等): example.test]（global）",
		"资产#3[ip] 192.0.2.1 → 命中资产拦截规则 [域名(全等): blocked.test]",
		"资产#1[app] #1 → 不在任务允许(白名单)范围内，不允许测试",
	}, hits)
}

func TestCheckAssetsInterceptSkipsUnneededReads(t *testing.T) {
	global := mockdb.NewMockAssetInterceptStore(t)
	assets := mockdb.NewMockAssetStore(t)
	s := service{global: global, assets: assets}
	hits, err := s.CheckAssetsIntercept(t.Context(), 7, nil)
	require.NoError(t, err)
	require.Nil(t, hits)

	global.EXPECT().List(t.Context()).Return(nil, nil).Twice()
	assets.EXPECT().ListTaskInterceptRules(int64(7)).Return([]db.AssetInterceptRule{
		{Enabled: false, Action: "allow", Kind: "exact_domain", Pattern: "example.test"},
	}, nil).Once()
	for _, taskID := range []int64{0, 7} {
		hits, err = s.CheckAssetsIntercept(t.Context(), taskID, []int64{1})
		require.NoError(t, err)
		require.Nil(t, hits)
	}
}

func TestCheckAssetsInterceptStopsOnReadError(t *testing.T) {
	global := mockdb.NewMockAssetInterceptStore(t)
	assets := mockdb.NewMockAssetStore(t)
	s := service{global: global, assets: assets}
	ids := []int64{1}
	failure := errors.New("read failed")
	global.EXPECT().List(t.Context()).Return(nil, failure).Once()
	_, err := s.CheckAssetsIntercept(t.Context(), 7, ids)
	require.ErrorIs(t, err, failure)

	global.EXPECT().List(t.Context()).Return([]db.AssetInterceptRule{
		{Enabled: true, Kind: "exact_ip", Pattern: "192.0.2.1"},
	}, nil).Twice()
	assets.EXPECT().ListTaskInterceptRules(int64(7)).Return(nil, failure).Once()
	_, err = s.CheckAssetsIntercept(t.Context(), 7, ids)
	require.ErrorIs(t, err, failure)

	assets.EXPECT().GetByIDs(ids).Return(nil, failure).Once()
	_, err = s.CheckAssetsIntercept(t.Context(), 0, ids)
	require.ErrorIs(t, err, failure)
}

func TestCheckAssetInputsEnforcesAvailableRulesOncePerBatch(t *testing.T) {
	global := mockdb.NewMockAssetInterceptStore(t)
	assets := mockdb.NewMockAssetStore(t)
	s := service{global: global, assets: assets}
	inputs := []dto.AssetInterceptTarget{
		{Type: "service", URL: "https://example.test/", ServiceIP: "192.0.2.1"},
		{Type: "ip", IP: "198.51.100.1", BoundDomains: []string{"inside.test"}},
	}
	failure := errors.New("read failed")
	global.EXPECT().List(t.Context()).Return([]db.AssetInterceptRule{
		{Enabled: true, Kind: "exact_ip", Pattern: "198.51.100.1"},
	}, failure).Once()
	assets.EXPECT().ListTaskInterceptRules(int64(7)).Return([]db.AssetInterceptRule{
		{Enabled: true, Action: "allow", Kind: "exact_domain", Pattern: "inside.test"},
	}, nil).Once()
	require.Equal(t, map[int]string{
		0: "资产 [service] https://example.test/ 不在任务允许(白名单)范围内，不允许测试，已禁止插入",
		1: "资产 [ip] 198.51.100.1 命中资产拦截规则 [IP(全等): 198.51.100.1]，已禁止插入",
	}, s.CheckAssetInputs(t.Context(), 7, inputs))

	global.EXPECT().List(t.Context()).Return([]db.AssetInterceptRule{
		{Enabled: true, Kind: "cidr", Pattern: "192.0.2.0/24"},
	}, nil).Once()
	assets.EXPECT().ListTaskInterceptRules(int64(7)).Return(nil, failure).Once()
	require.Equal(t, map[int]string{
		0: "资产 [service] https://example.test/ 命中资产拦截规则 [CIDR 网段: 192.0.2.0/24]，已禁止插入",
	}, s.CheckAssetInputs(t.Context(), 7, inputs))
}

func TestGateWithoutDatabase(t *testing.T) {
	gate := New()
	_, err := gate.CheckAssetsIntercept(t.Context(), 1, []int64{2})
	require.EqualError(t, err, "管理后台数据源(PostgreSQL)未连接")
	require.Nil(t, gate.CheckAssetInputs(t.Context(), 1, []dto.AssetInterceptTarget{{Type: "app"}}))
}
