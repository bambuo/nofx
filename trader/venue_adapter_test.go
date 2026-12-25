package trader

import (
	"context"
	"errors"
	"testing"
	"time"

	tradingdomain "nofx/domain/trading"
	"nofx/store"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type blockingVenue struct {
	*executionStub
}

func (s *blockingVenue) SubmitOrder(ctx context.Context, intent tradingdomain.OrderIntent) (tradingdomain.OrderReport, error) {
	base := tradingdomain.OrderReport{ClientOrderID: intent.ClientOrderID, Instrument: intent.Instrument, State: tradingdomain.OrderUnknown}
	select {
	case <-ctx.Done():
		return base, ctx.Err()
	case <-time.After(5 * time.Second):
		return base, nil
	}
}

func TestTypedVenueHonorsContextAtBoundary(t *testing.T) {
	stub := &blockingVenue{executionStub: &executionStub{}}
	at := &AutoTrader{id: "ctx-trader", exchange: "binance", execution: stub}
	quantity, _ := tradingdomain.NewQuantity(decimal.RequireFromString("1"))
	intent, err := tradingdomain.NewMarketOpenIntent("binance", "BTCUSDT", "ctx-timeout", tradingdomain.PositionLong, quantity, 2)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	report, err := at.submitOrder(ctx, intent)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Equal(t, tradingdomain.OrderUnknown, report.State)
	require.Less(t, time.Since(start), 500*time.Millisecond)
}

func TestTypedVenuePreservesPartialFillAlongsideTransportError(t *testing.T) {
	stub := &executionStub{placed: tradingdomain.OrderReport{
		VenueOrderID: "77", State: tradingdomain.OrderPendingConfirmation,
		FilledQuantity: testQuantity(t, "0.4"), AverageFillPrice: testPrice(t, "60.5"),
		RequestedQuantity: testQuantity(t, "0.75"),
	}, placedErr: errors.New("ack timeout")}
	at := &AutoTrader{id: "trader-1", exchange: "lighter", execution: stub}
	qty, _ := tradingdomain.NewQuantity(decimal.RequireFromString("0.75"))
	intent, err := tradingdomain.NewMarketOpenIntent("lighter", "BTC", "client-77", tradingdomain.PositionShort, qty, 3)
	require.NoError(t, err)
	report, err := at.submitOrder(context.Background(), intent)
	require.ErrorContains(t, err, "ack timeout")
	require.Equal(t, tradingdomain.PositionShort, stub.request.PositionSide)
	require.Equal(t, "0.75", stub.request.Quantity.String())
	require.Equal(t, 3, stub.request.Leverage)
	require.Equal(t, "77", report.VenueOrderID)
	require.Equal(t, tradingdomain.OrderPendingConfirmation, report.State)
	require.Equal(t, "0.4", report.FilledQuantity.String())
	require.Equal(t, "60.5", report.AverageFillPrice.String())
	require.False(t, report.IsTerminal())
}

func TestTypedVenueMapsUnknownStatusAndCloseIntent(t *testing.T) {
	stub := &executionStub{
		statuses: map[string]tradingdomain.OrderReport{
			"9": {VenueOrderID: "9", State: tradingdomain.OrderUnknown, FilledQuantity: testQuantity(t, "0.2"), Reason: "venue_future_state"},
		},
		closeReport: tradingdomain.OrderReport{VenueOrderID: "10", State: tradingdomain.OrderFilled, FilledQuantity: testQuantity(t, "0.5"), AverageFillPrice: testPrice(t, "99")},
	}
	at := &AutoTrader{id: "trader-1", exchange: "okx", execution: stub}
	instrument, _ := tradingdomain.NewInstrumentID("okx", "BTC-USDT-SWAP")
	reference, _ := tradingdomain.NewVenueOrderReference("9")
	report, err := at.executionVenue().ResolveOrder(context.Background(), instrument, reference)
	require.NoError(t, err)
	require.Equal(t, tradingdomain.OrderUnknown, report.State)
	require.False(t, report.IsTerminal())
	require.Equal(t, "0.2", report.FilledQuantity.String())

	qty, _ := tradingdomain.NewQuantity(decimal.RequireFromString("0.5"))
	closeIntent, err := tradingdomain.NewMarketCloseIntent("okx", "BTC-USDT-SWAP", "close-1", tradingdomain.PositionLong, qty)
	require.NoError(t, err)
	closed, err := at.submitOrder(context.Background(), closeIntent)
	require.NoError(t, err)
	require.Equal(t, tradingdomain.EffectClose, stub.request.Effect)
	require.Equal(t, tradingdomain.PositionLong, stub.request.PositionSide)
	require.Equal(t, tradingdomain.OrderFilled, closed.State)
}

func TestTypedOpenSubmissionPreservesPartialFillAndProtectionSize(t *testing.T) {
	stub := &executionStub{
		placed: tradingdomain.OrderReport{
			VenueOrderID: "88", State: tradingdomain.OrderFilled,
			FilledQuantity: testQuantity(t, "0.4"), AverageFillPrice: testPrice(t, "100"),
			RequestedQuantity: testQuantity(t, "0.5"),
		},
		placedErr: errors.New("cleanup warning"),
	}
	at := &AutoTrader{
		execution: stub, exchange: "binance",
		config:                AutoTraderConfig{StrategyConfig: &store.StrategyConfig{}},
		positionFirstSeenTime: map[string]int64{}, peakPnLCache: map[string]float64{},
	}
	open, err := tradingdomain.NewOpenPosition(tradingdomain.OpenPositionInput{
		Symbol: "BTCUSDT", Side: tradingdomain.PositionLong, Leverage: 3,
		NotionalUSD: 50, StopLoss: 90, TakeProfit: 120,
	})
	require.NoError(t, err)
	record := &store.DecisionAction{Quantity: 0.5}
	err = at.submitOpenPosition(open, record)
	require.ErrorContains(t, err, "cleanup warning")
	require.Empty(t, at.pendingOpens)
	require.Equal(t, []float64{0.4, 0.4}, stub.protections)
}

func TestAutoTraderPublicSnapshotsUseTypedVenue(t *testing.T) {
	stub := &executionStub{
		account: tradingdomain.AccountSnapshot{
			Currency:         "USDT",
			TotalEquity:      tradingdomain.NewMoney(decimal.RequireFromString("102"), "USDT"),
			WalletBalance:    tradingdomain.NewMoney(decimal.RequireFromString("100.5"), "USDT"),
			UnrealizedPnL:    tradingdomain.NewMoney(decimal.RequireFromString("1.5"), "USDT"),
			AvailableBalance: tradingdomain.NewMoney(decimal.RequireFromString("80"), "USDT"),
		},
		positions: []tradingdomain.PositionSnapshot{{
			Instrument: mustInstrument(t, "okx", "ETHUSDT"), Side: tradingdomain.PositionLong,
			Quantity: testQuantity(t, "2"), EntryPrice: testPrice(t, "100"), MarkPrice: testPrice(t, "110"),
			Leverage: 5, UnrealizedPnL: tradingdomain.NewMoney(decimal.RequireFromString("20"), "USDT"),
		}},
	}
	at := &AutoTrader{execution: stub, exchange: "okx", initialBalance: 100, positionFirstSeenTime: map[string]int64{}}
	account, err := at.GetAccountInfo()
	require.NoError(t, err)
	require.Equal(t, 102.0, account.TotalEquity)
	require.Equal(t, 80.0, account.AvailableBalance)
	positions, err := at.GetPositions()
	require.NoError(t, err)
	require.Len(t, positions, 1)
	require.Equal(t, "ETHUSDT", positions[0].Symbol)
	require.Equal(t, 2.0, positions[0].Quantity)
}

func mustInstrument(t *testing.T, venue, symbol string) tradingdomain.InstrumentID {
	t.Helper()
	instrument, err := tradingdomain.NewInstrumentID(venue, symbol)
	require.NoError(t, err)
	return instrument
}
