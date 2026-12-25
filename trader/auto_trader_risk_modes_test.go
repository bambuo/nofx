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
	require.Equal(t, risk.MarginUsage, last.ID)
	require.Equal(t, risk.Unavailable, last.Verdict)
	require.Empty(t, venue.request)

}
