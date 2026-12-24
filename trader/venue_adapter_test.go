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

type venueMapStub struct {
	GridTrader
	balance      map[string]any
	positions    []map[string]any
	fresh        []map[string]any
	submitResult map[string]any
	submitErr    error
	orderResult  map[string]any
	orderErr     error
	opened       string
	closed       string
	lastQty      float64
	lastLeverage int
	protections  []float64
}

type blockingSubmitLegacy struct {
	GridTrader
	entered chan struct{}
	release chan struct{}
}

func (s *blockingSubmitLegacy) OpenLong(string, float64, int) (map[string]any, error) {
	close(s.entered)
	<-s.release
	return map[string]any{"orderId": "late", "status": "FILLED", "executedQty": 1.0, "avgPrice": 100.0}, nil
}

func TestLegacyVenueHonorsContextAtTypedBoundary(t *testing.T) {
	stub := &blockingSubmitLegacy{entered: make(chan struct{}), release: make(chan struct{})}
	at := &AutoTrader{id: "ctx-trader", exchange: "binance", execution: newLegacyVenue(stub, "binance")}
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
	close(stub.release)
}

func (s *venueMapStub) GetBalance() (map[string]any, error)          { return s.balance, nil }
func (s *venueMapStub) GetPositions() ([]map[string]any, error)      { return s.positions, nil }
func (s *venueMapStub) GetFreshPositions() ([]map[string]any, error) { return s.fresh, nil }
func (s *venueMapStub) OpenLong(_ string, qty float64, leverage int) (map[string]any, error) {
	s.opened = "long"
	s.lastQty = qty
	s.lastLeverage = leverage
	return s.submitResult, s.submitErr
}
func (s *venueMapStub) OpenShort(_ string, qty float64, leverage int) (map[string]any, error) {
	s.opened = "short"
	s.lastQty = qty
	s.lastLeverage = leverage
	return s.submitResult, s.submitErr
}
func (s *venueMapStub) CloseLong(_ string, qty float64) (map[string]any, error) {
	s.closed = "long"
	s.lastQty = qty
	return s.submitResult, s.submitErr
}
func (s *venueMapStub) GetOrderStatus(string, string) (map[string]any, error) {
	return s.orderResult, s.orderErr
}
func (s *venueMapStub) SetStopLoss(_, _ string, qty, _ float64) error {
	s.protections = append(s.protections, qty)
	return nil
}
func (s *venueMapStub) SetTakeProfit(_, _ string, qty, _ float64) error {
	s.protections = append(s.protections, qty)
	return nil
}

func TestLegacyVenueAccountAndPositionsUseCanonicalValues(t *testing.T) {
	stub := &venueMapStub{
		balance: map[string]any{
			"currency": "usdt", "totalWalletBalance": "1000.10", "totalUnrealizedProfit": "12.35",
			"availableBalance": "800.50", "totalMarginUsed": "200.00",
		},
		fresh: []map[string]any{{
			"symbol": "BTCUSDT", "side": "short", "positionAmt": -0.125,
			"entryPrice": "60000.50", "markPrice": "59000.25", "leverage": "5",
			"unRealizedProfit": "62.53", "liquidationPrice": "72000",
		}},
	}
	venue := newLegacyVenue(stub, "binance")
	venue.now = func() time.Time { return time.Unix(123, 0).UTC() }
	account, err := venue.AccountSnapshot(context.Background())
	require.NoError(t, err)
	require.Equal(t, tradingdomain.Currency("USDT"), account.Currency)
	require.Equal(t, "1012.45", account.TotalEquity.Amount().String())
	require.Equal(t, "800.5", account.AvailableBalance.Amount().String())

	positions, err := venue.Positions(context.Background())
	require.NoError(t, err)
	require.Len(t, positions, 1)
	p := positions[0]
	require.Equal(t, "binance:BTCUSDT", p.Instrument.Key())
	require.Equal(t, tradingdomain.PositionShort, p.Side)
	require.Equal(t, "0.125", p.Quantity.String())
	require.Equal(t, "59000.25", p.MarkPrice.String())
	require.Equal(t, 5, p.Leverage)
	require.True(t, p.MarginUsed.Amount().Equal(decimal.RequireFromString("1475.00625")))
}

func TestLegacyVenuePreservesPartialFillAlongsideTransportError(t *testing.T) {
	stub := &venueMapStub{
		submitResult: map[string]any{
			"orderId": int64(77), "status": "submitted", "executedQty": "0.4", "avgPrice": "60.5",
		},
		submitErr: errors.New("ack timeout"),
	}
	venue := newLegacyVenue(stub, "lighter")
	qty, _ := tradingdomain.NewQuantity(decimal.RequireFromString("0.75"))
	intent, err := tradingdomain.NewMarketOpenIntent("lighter", "BTC", "client-77", tradingdomain.PositionShort, qty, 3)
	require.NoError(t, err)
	report, err := venue.SubmitOrder(context.Background(), intent)
	require.ErrorContains(t, err, "ack timeout")
	require.Equal(t, "short", stub.opened)
	require.Equal(t, 0.75, stub.lastQty)
	require.Equal(t, 3, stub.lastLeverage)
	require.Equal(t, "77", report.VenueOrderID)
	require.Equal(t, tradingdomain.OrderPendingConfirmation, report.State)
	require.Equal(t, "0.4", report.FilledQuantity.String())
	require.Equal(t, "60.5", report.AverageFillPrice.String())
	require.False(t, report.IsTerminal())
}

func TestLegacyVenueMapsUnknownStatusAndCloseIntent(t *testing.T) {
	stub := &venueMapStub{
		orderResult:  map[string]any{"orderId": "9", "status": "venue_future_state", "executedQty": "0.2"},
		submitResult: map[string]any{"orderId": "10", "status": "FILLED", "executedQty": "0.5", "avgPrice": "99"},
	}
	venue := newLegacyVenue(stub, "okx")
	instrument, _ := tradingdomain.NewInstrumentID("okx", "BTC-USDT-SWAP")
	report, err := venue.Order(context.Background(), instrument, "9")
	require.NoError(t, err)
	require.Equal(t, tradingdomain.OrderUnknown, report.State)
	require.False(t, report.IsTerminal())
	require.Equal(t, "0.2", report.FilledQuantity.String())

	qty, _ := tradingdomain.NewQuantity(decimal.RequireFromString("0.5"))
	closeIntent, err := tradingdomain.NewMarketCloseIntent("okx", "BTC-USDT-SWAP", "close-1", tradingdomain.PositionLong, qty)
	require.NoError(t, err)
	closed, err := venue.SubmitOrder(context.Background(), closeIntent)
	require.NoError(t, err)
	require.Equal(t, "long", stub.closed)
	require.Equal(t, tradingdomain.OrderFilled, closed.State)
}

func TestTypedOpenSubmissionPreservesPartialFillAndProtectionSize(t *testing.T) {
	stub := &venueMapStub{
		submitResult: map[string]any{"orderId": "88", "status": "FILLED", "executedQty": 0.4, "avgPrice": 100.0},
		submitErr:    errors.New("cleanup warning"),
	}
	at := &AutoTrader{
		execution: newLegacyVenue(stub, "binance"), exchange: "binance",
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
	stub := &venueMapStub{
		balance: map[string]any{"totalWalletBalance": "100.5", "totalUnrealizedProfit": "1.5", "availableBalance": "80", "currency": "USDT"},
		fresh:   []map[string]any{{"symbol": "ETHUSDT", "side": "long", "positionAmt": 2, "entryPrice": 100, "markPrice": 110, "leverage": 5, "unRealizedProfit": 20}},
	}
	at := &AutoTrader{execution: newLegacyVenue(stub, "okx"), exchange: "okx", initialBalance: 100, positionFirstSeenTime: map[string]int64{}}
	account, err := at.GetAccountInfo()
	require.NoError(t, err)
	require.Equal(t, 102.0, account["total_equity"])
	require.Equal(t, 80.0, account["available_balance"])
	positions, err := at.GetPositions()
	require.NoError(t, err)
	require.Len(t, positions, 1)
	require.Equal(t, "ETHUSDT", positions[0]["symbol"])
	require.Equal(t, 2.0, positions[0]["quantity"])
}
