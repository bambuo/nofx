package trader

import (
	"context"
	"errors"
	"math"
	"sync/atomic"
	"testing"
	"time"

	griddomain "nofx/domain/grid"
	tradingdomain "nofx/domain/trading"
	"nofx/kernel"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func testTradingQuantity(t *testing.T, value float64) tradingdomain.Quantity {
	t.Helper()
	quantity, err := tradingdomain.NewQuantity(decimal.NewFromFloat(value))
	require.NoError(t, err)
	return quantity
}

func TestGridBinanceStopAcknowledgement(t *testing.T) {
	for _, state := range []tradingdomain.OrderState{tradingdomain.OrderFilled, tradingdomain.OrderOpen} {
		t.Run(string(state), func(t *testing.T) {
			s := &executionStub{closeReport: tradingdomain.OrderReport{VenueOrderID: "111", State: state}}
			at := executionTrader(s)
			at.config.StrategyConfig.GridConfig.StopLossPct = 5
			l := &at.gridState.Levels[0]
			*l = kernel.GridLevelInfo{State: "filled", Side: "buy", PositionEntry: 100, PositionSize: 1}
			at.checkAndExecuteStopLoss()
			require.Equal(t, "111", l.CloseOrderID)
			at.checkAndExecuteStopLoss() // 查询失败，仍在等待同一订单
			s.statuses = map[string]tradingdomain.OrderReport{
				"111": {VenueOrderID: "111", State: tradingdomain.OrderFilled, FilledQuantity: testTradingQuantity(t, 1)},
			}
			at.checkAndExecuteStopLoss()
			at.checkAndExecuteStopLoss()
			require.Equal(t, []float64{1}, s.closes)
			require.Equal(t, griddomain.LevelStopped, l.State)
			require.Empty(t, l.CloseOrderID)
			require.Zero(t, l.PositionSize)
		})
	}
}

func TestGridFillRoundingBoundary(t *testing.T) {
	for _, q := range []float64{math.Nextafter(0.3, 1), math.Nextafter(0.3, 0), 0.3001} {
		g := &GridState{}
		l := kernel.GridLevelInfo{State: "pending", OrderQuantity: 0.3, Price: 100}
		g.applyGridFill(&l, &tradingdomain.OrderReport{State: tradingdomain.OrderFilled, FilledQuantity: testTradingQuantity(t, q)})
		if q == 0.3001 {
			require.Equal(t, griddomain.LevelPending, l.State)
			require.Zero(t, l.PositionSize)
			continue
		}
		require.Equal(t, griddomain.LevelFilled, l.State)
		require.Equal(t, 0.3, l.PositionSize)
		g.recordGridExit(&l, q, 100, 100)
		require.Equal(t, griddomain.LevelStopped, l.State)
		require.Zero(t, l.PositionSize)
	}
}

type reservedEntryStub struct {
	*executionStub
	entered chan struct{}
	release chan struct{}
	count   atomic.Int32
}

func (s *reservedEntryStub) SubmitOrder(ctx context.Context, intent tradingdomain.OrderIntent) (tradingdomain.OrderReport, error) {
	if s.count.Add(1) == 1 && s.entered != nil {
		close(s.entered)
		<-s.release
	}
	return s.executionStub.SubmitOrder(ctx, intent)
}

func TestGridReservationPreventsConcurrentEntry(t *testing.T) {
	s := &reservedEntryStub{
		executionStub: &executionStub{placed: tradingdomain.OrderReport{VenueOrderID: "a", State: tradingdomain.OrderOpen}},
		entered:       make(chan struct{}),
		release:       make(chan struct{}),
	}
	at := executionTrader(s)
	d := &kernel.Decision{Symbol: "BTC", Quantity: 0.1, Price: 100}
	done := make(chan error, 1)
	go func() { done <- at.placeGridLimitOrder(d, "BUY") }()
	select {
	case <-s.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("no submission")
	}
	second := at.placeGridLimitOrder(d, "BUY")
	close(s.release)
	require.NoError(t, <-done)
	require.ErrorContains(t, second, "unavailable")
	require.Equal(t, int32(1), s.count.Load())
	require.Equal(t, map[string]int{"a": 0}, at.gridState.OrderBook)
}

func TestGridReconcilesUnknownEntryBeforeRetry(t *testing.T) {
	s := &reservedEntryStub{executionStub: &executionStub{placedErr: errors.New("rejected")}}
	at := executionTrader(s)
	d := &kernel.Decision{Symbol: "BTC", Price: 99, Quantity: 0.3}
	require.ErrorContains(t, at.placeGridLimitOrder(d, "BUY"), "rejected")
	require.False(t, at.gridState.Levels[0].HasWorkingEntry())
	s.placedErr = errors.New("timeout")
	s.placed = tradingdomain.OrderReport{
		State: tradingdomain.OrderPendingConfirmation, ClientOrderIndex: 17,
		RequestedQuantity: testQuantity(t, "0.3"), LimitPrice: testPrice(t, "99"),
	}
	require.ErrorContains(t, at.placeGridLimitOrder(d, "BUY"), "awaiting confirmation")
	l := &at.gridState.Levels[0]
	require.Equal(t, griddomain.LevelPendingConfirmation, l.State)
	require.Equal(t, int64(17), l.ClientOrderIndex)
	require.Empty(t, at.gridState.OrderBook)
	require.Error(t, at.refreshGridOrders("", true))
	require.Error(t, at.placeGridLimitOrder(d, "BUY"))
	require.Equal(t, int32(2), s.count.Load())
	at.gridState.mu.RLock()
	current := at.gridState.pendingValueLocked()
	at.gridState.mu.RUnlock()
	require.InDelta(t, 29.7, current, 1e-10)
	s.lookup = &tradingdomain.OrderReport{
		ClientOrderIndex: 17, VenueOrderID: "778", State: tradingdomain.OrderPartiallyFilled,
		FilledQuantity: testQuantity(t, "0.1"), AverageFillPrice: testPrice(t, "99"),
	}
	require.NoError(t, at.refreshGridOrders("", false))
	require.Equal(t, griddomain.LevelPending, l.State)
	require.Equal(t, 0.2, l.OrderQuantity)
	require.Equal(t, 0.1, l.PositionSize)
	require.Equal(t, 99.0, l.PositionEntry)
	require.Equal(t, map[string]int{"778": 0}, at.gridState.OrderBook)
	s.lookup.State = tradingdomain.OrderFilled
	s.lookup.FilledQuantity = testQuantity(t, "0.3")
	require.NoError(t, at.refreshGridOrders("", false))
	require.Equal(t, griddomain.LevelFilled, l.State)
	require.Equal(t, 0.3, l.PositionSize)
	require.Empty(t, at.gridState.OrderBook)
}
