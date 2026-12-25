package hyperliquid

import (
	"context"
	"testing"

	"github.com/sonirico/go-hyperliquid"
	"github.com/stretchr/testify/require"
)

type marginInfoFixture struct {
	mode                string
	state               hyperliquid.UserState
	orders              []hyperliquid.FrontendOpenOrder
	ordersDex, stateDex string
	collateral          string
}

func (f *marginInfoFixture) QueryUserAbstractionState(context.Context, string) (string, error) {
	return f.mode, nil
}
func (f *marginInfoFixture) UserState(_ context.Context, _ string, dex ...string) (*hyperliquid.UserState, error) {
	f.stateDex = dex[0]
	return &f.state, nil
}
func (f *marginInfoFixture) FrontendOpenOrders(_ context.Context, _ string, dex ...string) ([]hyperliquid.FrontendOpenOrder, error) {
	f.ordersDex = dex[0]
	return f.orders, nil
}
func (f *marginInfoFixture) Meta(context.Context, ...string) (*hyperliquid.Meta, error) {
	return &hyperliquid.Meta{CollateralToken: 7}, nil
}
func (f *marginInfoFixture) SpotMeta(context.Context) (*hyperliquid.SpotMeta, error) {
	return &hyperliquid.SpotMeta{Tokens: []hyperliquid.SpotTokenInfo{{Index: 7, Name: f.collateral, IsCanonical: true}}}, nil
}

func TestStandardMarginSnapshotUsesDestinationClearinghouse(t *testing.T) {
	for _, tc := range []struct{ name, coin, dex string }{
		{"main perpetuals", "BTC", ""}, {"XYZ perpetuals", "xyz:TSLA", "xyz"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := &marginInfoFixture{
				mode: "disabled", collateral: "USDC", orders: []hyperliquid.FrontendOpenOrder{{Coin: tc.coin, ReduceOnly: true}},
				state: hyperliquid.UserState{
					MarginSummary:      hyperliquid.MarginSummary{AccountValue: "500", TotalMarginUsed: "310.25"},
					CrossMarginSummary: hyperliquid.MarginSummary{AccountValue: "200", TotalMarginUsed: "1"},
					Withdrawable:       "115",
				},
			}
			snapshot, err := standardMarginSnapshot(t.Context(), info, "wallet", tc.coin)
			require.NoError(t, err)
			require.True(t, snapshot.MarginUsedKnown)
			require.Equal(t, tc.dex, info.ordersDex)
			require.Equal(t, tc.dex, info.stateDex)
			require.Equal(t, "500", snapshot.TotalEquity.Amount().String())
			require.Equal(t, "310.25", snapshot.MarginUsed.Amount().String())
			require.Equal(t, "115", snapshot.AvailableBalance.Amount().String())
			info.collateral = "USDH"
			if tc.dex != "" {
				_, err := standardMarginSnapshot(t.Context(), info, "wallet", tc.coin)
				require.ErrorContains(t, err, "USDC")
			}
		})
	}
}

func TestStandardMarginSnapshotRejectsUnverifiedExposure(t *testing.T) {
	info := &marginInfoFixture{mode: "disabled", orders: []hyperliquid.FrontendOpenOrder{}, state: hyperliquid.UserState{
		MarginSummary: hyperliquid.MarginSummary{AccountValue: "100", TotalMarginUsed: "0"}, Withdrawable: "0",
	}}
	for _, mode := range []string{"unifiedAccount", "portfolioMargin", "dexAbstraction", "default", ""} {
		info.mode = mode
		_, err := standardMarginSnapshot(t.Context(), info, "wallet", "BTC")
		require.ErrorContains(t, err, "标准账户")
	}
	info.mode = "disabled"
	info.orders = []hyperliquid.FrontendOpenOrder{{Coin: "BTC", ReduceOnly: true, Children: []hyperliquid.FrontendOpenOrder{{Coin: "BTC"}}}}
	_, err := standardMarginSnapshot(t.Context(), info, "wallet", "BTC")
	require.ErrorContains(t, err, "挂单")
	info.orders = []hyperliquid.FrontendOpenOrder{{Coin: "@1"}}
	snapshot, err := standardMarginSnapshot(t.Context(), info, "wallet", "BTC")
	require.NoError(t, err)
	require.True(t, snapshot.MarginUsedKnown)
	require.True(t, snapshot.AvailableBalance.Amount().IsZero())
	info.state.MarginSummary.TotalMarginUsed = ""
	_, err = standardMarginSnapshot(t.Context(), info, "wallet", "BTC")
	require.ErrorContains(t, err, "缺少有效")
}
