package trader

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"

	griddomain "nofx/domain/grid"
	tradingdomain "nofx/domain/trading"
	"nofx/kernel"
	"nofx/store"

	"github.com/stretchr/testify/require"
)

type safetyStub struct {
	*executionStub
	queryErr, cancelErr, exitErr error
	flatAfterClose               bool
	shorts                       []float64
	calls                        atomic.Int32
	ready, release               chan struct{}
}

func (s *safetyStub) Positions(context.Context) ([]tradingdomain.PositionSnapshot, error) {
	if s.ready != nil {
		s.ready <- struct{}{}
		<-s.release
	}
	if s.flatAfterClose && len(s.shorts) > 0 {
		return nil, nil
	}
	return s.executionStub.positions, s.queryErr
}

func (s *safetyStub) CancelOrders(ctx context.Context, request tradingdomain.CancelOrderRequest) error {
	if s.cancelErr != nil {
		return s.cancelErr
	}
	return s.executionStub.CancelOrders(ctx, request)
}

func (s *safetyStub) SubmitOrder(ctx context.Context, intent tradingdomain.OrderIntent) (tradingdomain.OrderReport, error) {
	if intent.Effect == tradingdomain.EffectClose {
		if intent.PositionSide == tradingdomain.PositionShort {
			s.shorts = append(s.shorts, intent.Quantity.Decimal().InexactFloat64())
			return tradingdomain.OrderReport{}, s.exitErr
		}
		return s.executionStub.SubmitOrder(ctx, intent)
	}
	if intent.Type == tradingdomain.OrderTypeLimit {
		s.request = intent
		count := s.calls.Add(1)
		report := s.placed
		if report.VenueOrderID == "" {
			report.VenueOrderID = fmt.Sprint(count)
		}
		if report.State == "" {
			report.State = tradingdomain.OrderOpen
		}
		if report.Instrument.Venue == "" {
			report.Instrument = intent.Instrument
		}
		if report.RequestedQuantity.IsZero() {
			report.RequestedQuantity = intent.Quantity
		}
		if report.LimitPrice.Decimal().IsZero() {
			report.LimitPrice = intent.Price
		}
		return report, nil
	}
	if intent.Effect == tradingdomain.EffectOpen && intent.Type == tradingdomain.OrderTypeMarket {
		s.calls.Add(1)
		report := tradingdomain.OrderReport{
			Instrument: intent.Instrument, Effect: intent.Effect, PositionSide: intent.PositionSide, Side: intent.Side,
			State: tradingdomain.OrderPendingConfirmation, ClientOrderIndex: 33, RequestedQuantity: intent.Quantity,
		}
		if intent.PositionSide == tradingdomain.PositionShort {
			return report, errors.New("lost acknowledgement")
		}
		return report, errors.New("lookup timeout")
	}
	return s.executionStub.SubmitOrder(ctx, intent)
}

func safetyTrader(t *testing.T) (*AutoTrader, *safetyStub) {
	t.Helper()
	s := &safetyStub{executionStub: &executionStub{
		positions: []tradingdomain.PositionSnapshot{testPosition(t, "BTC", tradingdomain.PositionShort, "0.6", "100")},
	}}
	at := executionTrader(s)
	at.config.StrategyConfig.GridConfig.Symbol = "BTCUSDT"
	return at, s
}

func TestSafetyGridExposure(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*testing.T, *safetyStub)
	}{
		{"bare ticker", func(*testing.T, *safetyStub) {}},
		{"query failure", func(_ *testing.T, s *safetyStub) { s.queryErr = errors.New("timeout") }},
		{"invalid price", func(t *testing.T, s *safetyStub) {
			s.positions[0] = testPosition(t, "BTC", tradingdomain.PositionShort, "0.6", "0")
		}},
		{"hedged legs", func(t *testing.T, s *safetyStub) {
			instrument, _ := tradingdomain.NewInstrumentID("unknown", "BTC-USDT-SWAP")
			s.positions = []tradingdomain.PositionSnapshot{
				testPosition(t, "BTC", tradingdomain.PositionShort, "0.3", "100"),
				{Instrument: instrument, Side: tradingdomain.PositionShort, Quantity: testQuantity(t, "0.3"), EntryPrice: testPrice(t, "100")},
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			at, s := safetyTrader(t)
			tc.setup(t, s)
			d := &kernel.Decision{Symbol: "BTCUSDT", Price: 100, Quantity: 0.5}
			require.Error(t, at.placeGridLimitOrder(d, "BUY"))
			require.Zero(t, s.calls.Load())
			require.False(t, at.gridState.Levels[0].HasWorkingEntry())
			s.queryErr = nil
			s.positions = []tradingdomain.PositionSnapshot{testPosition(t, "BTCUSDC", tradingdomain.PositionLong, "1", "100")}
			require.NoError(t, at.placeGridLimitOrder(d, "BUY"))
		})
	}
}

func TestSafetyConcurrentGridBudget(t *testing.T) {
	at, s := safetyTrader(t)
	at.config.StrategyConfig.GridConfig.GridCount = 2
	at.gridState.Levels = append(at.gridState.Levels, kernel.GridLevelInfo{Price: 100})
	s.ready = make(chan struct{}, 2)
	s.release = make(chan struct{})
	results := make(chan error, 2)
	for i := range 2 {
		go func(level int) {
			results <- at.placeGridLimitOrder(&kernel.Decision{LevelIndex: level, Symbol: "BTCUSDT", Price: 100, Quantity: 0.3}, "BUY")
		}(i)
	}
	<-s.ready
	<-s.ready
	close(s.release)
	first, second := <-results, <-results
	require.NotEqual(t, first == nil, second == nil)
	require.Equal(t, int32(1), s.calls.Load())
	require.Equal(t, 30.0, at.gridState.pendingValueLocked())
}

func TestSafetyEmergencyExit(t *testing.T) {
	t.Run("short with positive amount", func(t *testing.T) {
		at, s := safetyTrader(t)
		s.flatAfterClose = true
		s.positions = append(s.positions, testPosition(t, "ETH", tradingdomain.PositionLong, "2", "100"))
		require.NoError(t, at.emergencyExit("drawdown"))
		require.Equal(t, []float64{0.6}, s.shorts)
		require.Empty(t, s.closes)
		require.True(t, at.gridState.IsPaused)
	})
	t.Run("failures and remaining exposure", func(t *testing.T) {
		at, s := safetyTrader(t)
		s.cancelErr = errors.New("cancel timeout")
		s.exitErr = errors.New("close rejected")
		err := at.emergencyExit("drawdown")
		require.ErrorIs(t, err, s.cancelErr)
		require.ErrorIs(t, err, s.exitErr)
		require.ErrorContains(t, err, "still has")
		require.True(t, at.gridState.IsPaused)
	})
	t.Run("unconfirmed flat", func(t *testing.T) {
		at, _ := safetyTrader(t)
		require.ErrorContains(t, at.emergencyExit("drawdown"), "still has")
	})
	t.Run("position query failed", func(t *testing.T) {
		at, s := safetyTrader(t)
		s.queryErr = errors.New("account timeout")
		require.ErrorIs(t, at.emergencyExit("drawdown"), s.queryErr)
	})
}

func TestSafetyStopBeforeModelFailure(t *testing.T) {
	at, s := safetyTrader(t)
	at.isRunning = true
	at.gridState.IsInitialized = true
	at.config.StrategyConfig.GridConfig.StopLossPct = 5
	at.gridState.Levels[0] = kernel.GridLevelInfo{State: "pending_confirmation", ClientOrderIndex: 44, OrderQuantity: 1, Price: 100, Side: "buy"}
	s.lookup = &tradingdomain.OrderReport{
		VenueOrderID: "12", ClientOrderIndex: 44, State: tradingdomain.OrderFilled,
		FilledQuantity: testQuantity(t, "1"), AverageFillPrice: testPrice(t, "100"),
	}
	s.closeReport = tradingdomain.OrderReport{State: tradingdomain.OrderFilled, FilledQuantity: testQuantity(t, "1")}
	offline := errors.New("model offline")
	for range 2 {
		require.ErrorIs(t, at.runGridCycle(func() error {
			require.Equal(t, griddomain.LevelStopped, at.gridState.Levels[0].State)
			return offline
		}), offline)
	}
	require.Equal(t, []float64{1}, s.closes)
}

func TestSafetyPendingOpen(t *testing.T) {
	for _, side := range []string{"long", "short"} {
		t.Run(side, func(t *testing.T) {
			at, s := safetyTrader(t)
			d := &kernel.Decision{Symbol: "BTCUSDT", StopLoss: 80, TakeProfit: 120}
			action := &store.DecisionAction{Quantity: 1}
			require.Error(t, at.submitOpen(d, action, side))
			at.reconcilePendingOpens()
			d.Symbol = "BTC-PERP"
			require.ErrorContains(t, at.submitOpen(d, action, side), "awaiting confirmation")
			require.Equal(t, int32(1), s.calls.Load())
			s.lookup = &tradingdomain.OrderReport{VenueOrderID: "55", ClientOrderIndex: 33, State: tradingdomain.OrderOpen}
			at.reconcilePendingOpens()
			require.Empty(t, s.protections)
			s.lookup.State = tradingdomain.OrderCanceled
			s.lookup.FilledQuantity = testQuantity(t, "0.4")
			at.reconcilePendingOpens()
			at.reconcilePendingOpens()
			require.Empty(t, at.pendingOpens)
			require.Equal(t, []float64{0.4, 0.4}, s.protections)
			require.Contains(t, at.positionFirstSeenTime, "BTCUSDT_"+side)
		})
	}
	t.Run("zero fill releases reservation", func(t *testing.T) {
		at, s := safetyTrader(t)
		require.Error(t, at.submitOpen(&kernel.Decision{Symbol: "BTC"}, &store.DecisionAction{Quantity: 1}, "long"))
		s.lookup = &tradingdomain.OrderReport{VenueOrderID: "55", ClientOrderIndex: 33, State: tradingdomain.OrderCanceled}
		at.reconcilePendingOpens()
		require.Empty(t, at.pendingOpens)
		require.Empty(t, s.protections)
	})
}

func TestSafetyFillDuringExposureQuery(t *testing.T) {
	at, s := safetyTrader(t)
	at.config.StrategyConfig.GridConfig.GridCount = 2
	g := at.gridState
	g.Levels = append(g.Levels, kernel.GridLevelInfo{State: "pending", OrderID: "other", OrderQuantity: 0.3, OrderPrice: 100})
	s.ready = make(chan struct{}, 1)
	s.release = make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- at.placeGridLimitOrder(&kernel.Decision{Symbol: "BTCUSDT", Price: 100, Quantity: 0.3}, "BUY")
	}()
	<-s.ready
	g.mu.Lock()
	g.applyGridFill(&g.Levels[1], &tradingdomain.OrderReport{VenueOrderID: "other", State: tradingdomain.OrderFilled, FilledQuantity: testTradingQuantity(t, 0.3)})
	g.mu.Unlock()
	close(s.release)
	require.ErrorContains(t, <-done, "during position query")
	require.Zero(t, s.calls.Load())
	require.False(t, g.Levels[0].HasWorkingEntry())
}
