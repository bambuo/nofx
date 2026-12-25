package hyperliquid

import (
	"context"
	"encoding/json"
	"testing"

	tradingdomain "nofx/domain/trading"

	"github.com/sonirico/go-hyperliquid"
	"github.com/stretchr/testify/require"
)

type unifiedMarginFixture struct {
	marginInfoFixture
	mode         string
	dexs         hyperliquid.MixedArray
	metas        []*hyperliquid.Meta
	states       map[string]*hyperliquid.UserState
	orders       map[string][]hyperliquid.FrontendOpenOrder
	spot         hyperliquid.SpotUserState
	reread       string
	available    hyperliquid.UserActiveAssetData
	readDexs     []string
	balanceReads int
}

func (f *unifiedMarginFixture) QueryUserAbstractionState(context.Context, string) (string, error) {
	return f.mode, nil
}
func (f *unifiedMarginFixture) PerpDexs(context.Context) (hyperliquid.MixedArray, error) {
	return f.dexs, nil
}
func (f *unifiedMarginFixture) AllPerpMetas(context.Context) ([]*hyperliquid.Meta, error) {
	return f.metas, nil
}
func (f *unifiedMarginFixture) SpotMeta(context.Context) (*hyperliquid.SpotMeta, error) {
	return &hyperliquid.SpotMeta{Tokens: []hyperliquid.SpotTokenInfo{{Index: 0, Name: "USDC", IsCanonical: true}}}, nil
}
func (f *unifiedMarginFixture) UserState(_ context.Context, _ string, dex ...string) (*hyperliquid.UserState, error) {
	f.readDexs = append(f.readDexs, dex[0])
	return f.states[dex[0]], nil
}
func (f *unifiedMarginFixture) FrontendOpenOrders(_ context.Context, _ string, dex ...string) ([]hyperliquid.FrontendOpenOrder, error) {
	return f.orders[dex[0]], nil
}
func (f *unifiedMarginFixture) SpotUserState(context.Context, string) (*hyperliquid.SpotUserState, error) {
	f.balanceReads++
	if f.balanceReads == 2 && f.reread != "" {
		f.spot.Balances[0].Total = f.reread
	}
	return &f.spot, nil
}
func (f *unifiedMarginFixture) UserActiveAssetData(context.Context, string, string) (*hyperliquid.UserActiveAssetData, error) {
	return &f.available, nil
}
func newUnifiedMarginFixture(t *testing.T) *unifiedMarginFixture {
	t.Helper()
	f := &unifiedMarginFixture{
		mode: "unifiedAccount",
		metas: []*hyperliquid.Meta{
			{CollateralToken: 0, Universe: []hyperliquid.AssetInfo{{Name: "BTC"}}},
			{CollateralToken: 0, Universe: []hyperliquid.AssetInfo{{Name: "xyz:TSLA"}}},
			{CollateralToken: 42, Universe: []hyperliquid.AssetInfo{{Name: "other:ABC"}}},
		},
		states: map[string]*hyperliquid.UserState{
			"":    {AssetPositions: []hyperliquid.AssetPosition{}, CrossMaintenanceMarginUsed: "0", MarginSummary: hyperliquid.MarginSummary{AccountValue: "750"}},
			"xyz": {AssetPositions: []hyperliquid.AssetPosition{}, CrossMaintenanceMarginUsed: "0", MarginSummary: hyperliquid.MarginSummary{AccountValue: "900"}},
		},
		orders:    map[string][]hyperliquid.FrontendOpenOrder{"": {}, "xyz": {}},
		spot:      hyperliquid.SpotUserState{Balances: []hyperliquid.SpotBalance{{Coin: "USDC", Token: 0, Total: "1000", Hold: "0"}, {Coin: "USDT", Token: 42, Total: "9000", Hold: "0"}}},
		available: hyperliquid.UserActiveAssetData{User: "wallet", Coin: "BTC", Leverage: hyperliquid.Leverage{Type: "cross"}, AvailableToTrade: []string{"850", "800"}},
	}
	require.NoError(t, json.Unmarshal([]byte(`[null,{"name":"xyz"},{"name":"other"}]`), &f.dexs))
	return f
}

func TestUnifiedFlatMarginSnapshotUsesOneCollateralPool(t *testing.T) {
	f := newUnifiedMarginFixture(t)
	snapshot, err := marginSnapshotForOpen(t.Context(), f, "wallet", "BTC", tradingdomain.MarginCross)
	require.NoError(t, err)
	require.True(t, snapshot.MarginUsedKnown)
	require.Equal(t, "1000", snapshot.TotalEquity.Amount().String())
	require.Equal(t, "800", snapshot.AvailableBalance.Amount().String())
	require.True(t, snapshot.MarginUsed.Amount().IsZero())
	require.Equal(t, []string{"", "xyz"}, f.readDexs)
	require.Equal(t, 2, f.balanceReads)
}

func TestUnifiedMarginSnapshotRejectsUnverifiedEquity(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		mutate     func(*unifiedMarginFixture)
	}{
		{"shared DEX position", "存在仓位", func(f *unifiedMarginFixture) {
			f.states["xyz"].AssetPositions = append(f.states["xyz"].AssetPositions, hyperliquid.AssetPosition{Position: hyperliquid.Position{Coin: "xyz:TSLA", Szi: "1"}})
		}},
		{"missing shared DEX", "仓位数据缺失", func(f *unifiedMarginFixture) { delete(f.states, "xyz") }},
		{"pending spot order", "挂单占用", func(f *unifiedMarginFixture) { f.orders[""] = []hyperliquid.FrontendOpenOrder{{Coin: "@1"}} }},
		{"maintenance mismatch", "相互验证", func(f *unifiedMarginFixture) { f.states["xyz"].CrossMaintenanceMarginUsed = "2" }},
		{"held funds", "冻结", func(f *unifiedMarginFixture) { f.spot.Balances[0].Hold = "25" }},
		{"balance changed", "余额发生变化", func(f *unifiedMarginFixture) { f.reread = "975" }},
		{"metadata mismatch", "元数据不一致", func(f *unifiedMarginFixture) { f.metas = f.metas[:2] }},
		{"isolated asset setting", "未确认目标标的", func(f *unifiedMarginFixture) { f.available.Leverage.Type = "isolated" }},
		{"portfolio stays unsupported", "账户模式", func(f *unifiedMarginFixture) { f.mode = "portfolioMargin" }},
		{"unknown abstraction mode", "账户模式", func(f *unifiedMarginFixture) { f.mode = "default" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUnifiedMarginFixture(t)
			tc.mutate(f)
			snapshot, err := marginSnapshotForOpen(t.Context(), f, "wallet", "BTC", tradingdomain.MarginCross)
			require.ErrorContains(t, err, tc.want)
			require.False(t, snapshot.MarginUsedKnown)
		})
	}
	f := newUnifiedMarginFixture(t)
	_, err := marginSnapshotForOpen(t.Context(), f, "wallet", "BTC", tradingdomain.MarginIsolated)
	require.ErrorContains(t, err, "仅支持主 DEX")
}
