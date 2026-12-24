package trader

import (
	"strings"
	"testing"
	"time"

	tradingdomain "nofx/domain/trading"
	"nofx/kernel"

	"github.com/stretchr/testify/require"
)

func TestProposalUniverseFilterPreservesTypedIntent(t *testing.T) {
	at := &AutoTrader{}
	ctx := &kernel.Context{
		CandidateCoins: []kernel.CandidateCoin{{Symbol: "xyz:INTC"}},
		Positions:      []kernel.PositionInfo{{Symbol: "xyz:INTC", Side: "long"}},
	}
	close, err := tradingdomain.NewClosePosition(tradingdomain.ClosePositionInput{Symbol: "INTCUSDT", Side: tradingdomain.PositionLong})
	require.NoError(t, err)
	open, err := tradingdomain.NewOpenPosition(tradingdomain.OpenPositionInput{Symbol: "NOTALLOWED", Side: tradingdomain.PositionLong, Leverage: 2, NotionalUSD: 100, StopLoss: 90, TakeProfit: 120})
	require.NoError(t, err)

	filtered := at.filterProposalsToStrategyUniverse([]tradingdomain.Proposal{close, open}, ctx)
	require.Len(t, filtered, 1)
	_, ok := filtered[0].(tradingdomain.ClosePosition)
	require.True(t, ok)
	require.Equal(t, "xyz:INTC", filtered[0].Symbol())
}

func TestDecisionActionRecordUsesTypedFields(t *testing.T) {
	open, err := tradingdomain.NewOpenPosition(tradingdomain.OpenPositionInput{
		Symbol: "BTCUSDT", Side: tradingdomain.PositionShort, Leverage: 3, NotionalUSD: 500,
		StopLoss: 110, TakeProfit: 80, Confidence: 75, Reasoning: "breakdown",
	})
	require.NoError(t, err)
	record := decisionActionRecord(open)
	require.Equal(t, "open_short", record.Action)
	require.Equal(t, 3, record.Leverage)
	require.Equal(t, 110.0, record.StopLoss)
	require.Equal(t, 80.0, record.TakeProfit)
	require.Equal(t, 75, record.Confidence)

	close, err := tradingdomain.NewClosePosition(tradingdomain.ClosePositionInput{Symbol: "BTCUSDT", Side: tradingdomain.PositionShort})
	require.NoError(t, err)
	closedRecord := decisionActionRecord(close)
	require.Equal(t, "close_short", closedRecord.Action)
	require.Zero(t, closedRecord.Leverage)
	require.Zero(t, closedRecord.StopLoss)
}

func TestProposalThrottleUsesTypedActionAndSymbol(t *testing.T) {
	at := &AutoTrader{}
	ctx := &kernel.Context{Positions: []kernel.PositionInfo{{
		Symbol: "xyz:INTC", Side: "long", UnrealizedPnLPct: -0.3,
		UpdateTime: time.Now().Add(-20 * time.Minute).UnixMilli(),
	}}}
	close, err := tradingdomain.NewClosePosition(tradingdomain.ClosePositionInput{Symbol: "xyz:INTC", Side: tradingdomain.PositionLong})
	require.NoError(t, err)
	reason := at.proposalThrottleReason(close, ctx, 0)
	require.True(t, strings.Contains(reason, "min AI-managed hold"), reason)
}
