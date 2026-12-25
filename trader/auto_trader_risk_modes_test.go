package trader

import (
	"context"
	"testing"

	"nofx/domain/risk"
	tradingdomain "nofx/domain/trading"
	"nofx/store"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type marginReviewVenue struct {
	*executionStub
	fresh      tradingdomain.AccountSnapshot
	freshReads int
}

func (v *marginReviewVenue) FreshAccountSnapshot(context.Context) (tradingdomain.AccountSnapshot, error) {
	v.freshReads++
	return v.fresh, nil
}

func (v *marginReviewVenue) ReviewOpenMargin(context.Context, tradingdomain.InstrumentID, tradingdomain.MarginMode) (tradingdomain.OpenMarginBasis, error) {
	v.freshReads++
	return tradingdomain.NewOpenMarginBasis(v.fresh)
}

func TestEnforcedOpenReviewUsesLiveQuoteAndFreshMargin(t *testing.T) {
	money := func(value int64) tradingdomain.Money {
		return tradingdomain.NewMoney(decimal.NewFromInt(value), "USDT")
	}
	account := tradingdomain.AccountSnapshot{
		TotalEquity: money(100), AvailableBalance: money(100), MarginUsed: money(0), MarginUsedKnown: true,
	}
	venue := &marginReviewVenue{executionStub: &executionStub{account: account, price: testPrice(t, "96")}, fresh: account}
	venue.fresh.MarginUsed = money(90)
	strategy := store.GetDefaultStrategyConfig("zh")
	strategy.RiskControl.EnforceMarketRiskReward = true
	strategy.RiskControl.EnforceMaxMarginUsage = true
	at := &AutoTrader{execution: venue, config: AutoTraderConfig{StrategyConfig: &strategy}}
	open, err := tradingdomain.NewOpenPosition(tradingdomain.OpenPositionInput{
		Symbol: "SOLUSDT", Side: tradingdomain.PositionLong, Leverage: 5, NotionalUSD: 60, StopLoss: 90, TakeProfit: 120,
	})
	require.NoError(t, err)
	action := &store.DecisionAction{}
	require.Error(t, at.executeOpenWithRecordContext(t.Context(), open, action))
	require.Equal(t, 1, venue.freshReads)
	require.Equal(t, risk.MarginUsage, action.RiskChecks[len(action.RiskChecks)-1].ID)
	require.Empty(t, venue.request)

	venue.fresh.MarginUsed = money(0)
	venue.price = testPrice(t, "100")
	action = &store.DecisionAction{}
	require.Error(t, at.executeOpenWithRecordContext(t.Context(), open, action))
	require.Equal(t, risk.RuleID("market_risk_reward"), action.RiskChecks[len(action.RiskChecks)-1].ID)
	require.Empty(t, venue.request)
	// A nonnegative amount is still unusable when its denomination differs from equity.
	venue.fresh.MarginUsed = tradingdomain.ZeroMoney("BTC")
	venue.price = testPrice(t, "96")
	action = &store.DecisionAction{}
	require.Error(t, at.executeOpenWithRecordContext(t.Context(), open, action))
	last := action.RiskChecks[len(action.RiskChecks)-1]
	require.Equal(t, risk.RuleID("margin_review"), last.ID)
	require.Equal(t, risk.Unavailable, last.Verdict)
	require.Empty(t, venue.request)

}

type scopedMarginReviewVenue struct {
	*marginReviewVenue
	instrument tradingdomain.InstrumentID
	mode       tradingdomain.MarginMode
}

func (v *scopedMarginReviewVenue) FreshAccountSnapshotForOpen(_ context.Context, instrument tradingdomain.InstrumentID, mode tradingdomain.MarginMode) (tradingdomain.AccountSnapshot, error) {
	v.instrument, v.mode = instrument, mode
	return v.fresh, nil
}

func (v *scopedMarginReviewVenue) ReviewOpenMargin(_ context.Context, instrument tradingdomain.InstrumentID, mode tradingdomain.MarginMode) (tradingdomain.OpenMarginBasis, error) {
	v.instrument, v.mode = instrument, mode
	return tradingdomain.NewOpenMarginBasis(v.fresh)
}

func TestEnforcedMarginUsesOrderClearingScope(t *testing.T) {
	money := func(value int64) tradingdomain.Money {
		return tradingdomain.NewMoney(decimal.NewFromInt(value), "USDC")
	}
	base := &marginReviewVenue{executionStub: &executionStub{price: testPrice(t, "96")}, fresh: tradingdomain.AccountSnapshot{
		TotalEquity: money(100), AvailableBalance: money(100), MarginUsed: money(85), MarginUsedKnown: true,
	}}
	venue := &scopedMarginReviewVenue{marginReviewVenue: base}
	strategy := store.GetDefaultStrategyConfig("zh")
	strategy.RiskControl.EnforceMaxMarginUsage = true
	strategy.RiskControl.EnforceMarketRiskReward = true
	at := &AutoTrader{execution: venue, exchange: "hyperliquid", config: AutoTraderConfig{StrategyConfig: &strategy, IsCrossMargin: true}}
	open, err := tradingdomain.NewOpenPosition(tradingdomain.OpenPositionInput{
		Symbol: "xyz:TSLA", Side: tradingdomain.PositionLong, Leverage: 5, NotionalUSD: 50, StopLoss: 90, TakeProfit: 120,
	})
	require.NoError(t, err)
	action := &store.DecisionAction{}
	require.Error(t, at.executeOpenWithRecordContext(t.Context(), open, action))
	require.Equal(t, tradingdomain.InstrumentID{Venue: "hyperliquid", Symbol: "xyz:TSLA"}, venue.instrument)
	require.Equal(t, tradingdomain.MarginCross, venue.mode)
	require.Zero(t, venue.freshReads)
	require.Equal(t, risk.MarginUsage, action.RiskChecks[len(action.RiskChecks)-1].ID)
	require.Empty(t, venue.request)
}
