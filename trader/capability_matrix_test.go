package trader

import (
	"testing"

	tradingdomain "nofx/domain/trading"
	"nofx/trader/aster"
	"nofx/trader/binance"
	"nofx/trader/bitget"
	"nofx/trader/bybit"
	"nofx/trader/gate"
	"nofx/trader/hyperliquid"
	"nofx/trader/indodax"
	"nofx/trader/kucoin"
	"nofx/trader/lighter"
	"nofx/trader/okx"

	"github.com/stretchr/testify/require"
)

func TestAdapterCapabilityMatrix(t *testing.T) {
	type expected struct {
		name                                           string
		venue                                          any
		derivative, spot, protection, atomic, leverage bool
		reviewer, orderBook, history                   bool
	}
	cases := []expected{
		{"aster", (*aster.AsterTrader)(nil), true, false, true, true, true, true, true, true},
		{"binance", (*binance.FuturesTrader)(nil), true, false, true, true, true, true, true, true},
		{"bitget", (*bitget.BitgetTrader)(nil), true, false, true, true, true, true, true, true},
		{"bybit", (*bybit.BybitTrader)(nil), true, false, true, true, true, true, true, true},
		{"okx", (*okx.OKXTrader)(nil), true, false, true, true, true, true, true, true},
		{"gate", (*gate.GateTrader)(nil), true, false, true, true, false, true, true, true},
		{"kucoin", (*kucoin.KuCoinTrader)(nil), true, false, true, true, true, true, true, true},
		{"hyperliquid", (*hyperliquid.HyperliquidTrader)(nil), true, false, true, true, false, true, true, true},
		{"lighter", (*lighter.LighterTraderV2)(nil), true, false, true, true, false, true, true, true},
		{"indodax", (*indodax.IndodaxTrader)(nil), false, true, false, false, false, false, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, derivative := tc.venue.(tradingdomain.DerivativeVenue)
			_, spot := tc.venue.(tradingdomain.SpotVenue)
			_, protection := tc.venue.(tradingdomain.ProtectionManager)
			_, atomic := tc.venue.(tradingdomain.ContractSettingsWriter)
			_, leverage := tc.venue.(tradingdomain.LeverageConfigurator)
			_, reviewer := tc.venue.(tradingdomain.OpenMarginReviewer)
			_, orderBook := tc.venue.(tradingdomain.OrderBookReader)
			_, history := tc.venue.(tradingdomain.TradeHistoryReader)
			require.Equal(t, tc.derivative, derivative, "DerivativeVenue")
			require.Equal(t, tc.spot, spot, "SpotVenue")
			require.Equal(t, tc.protection, protection, "ProtectionManager")
			require.Equal(t, tc.atomic, atomic, "ContractSettingsWriter")
			require.Equal(t, tc.leverage, leverage, "LeverageConfigurator")
			require.Equal(t, tc.reviewer, reviewer, "OpenMarginReviewer")
			require.Equal(t, tc.orderBook, orderBook, "OrderBookReader")
			require.Equal(t, tc.history, history, "TradeHistoryReader")
			_, resolver := tc.venue.(tradingdomain.OrderResolver)
			_, canceler := tc.venue.(tradingdomain.OrderCanceler)
			require.True(t, resolver, "OrderResolver")
			require.True(t, canceler, "OrderCanceler")
			reporter, ok := tc.venue.(tradingdomain.OrderCapabilityReporter)
			require.True(t, ok, "OrderCapabilityReporter")
			caps, err := reporter.OrderCapabilities(t.Context(), tradingdomain.InstrumentID{})
			require.NoError(t, err)
			if tc.name == "indodax" {
				require.True(t, caps.Supports(tradingdomain.OrderTypeLimit, tradingdomain.EffectSpot))
				require.False(t, caps.Supports(tradingdomain.OrderTypeMarket, tradingdomain.EffectOpen))
			} else {
				require.True(t, caps.Supports(tradingdomain.OrderTypeMarket, tradingdomain.EffectOpen))
				require.True(t, caps.Supports(tradingdomain.OrderTypeLimit, tradingdomain.EffectOpen), "official limit-order support")
				require.False(t, caps.Supports(tradingdomain.OrderTypeLimit, tradingdomain.EffectSpot))
			}
			if tc.name != "lighter" {
				index, err := tradingdomain.NewClientIndexReference(7)
				require.NoError(t, err)
				_, err = tc.venue.(tradingdomain.OrderResolver).ResolveOrder(t.Context(), tradingdomain.InstrumentID{Venue: tc.name, Symbol: "BTC"}, index)
				require.ErrorIs(t, err, tradingdomain.ErrUnsupportedCapability, "numeric client index lookup is Lighter-only")
			}
		})
	}
}
