package trader

import (
	"errors"
	"fmt"
	"github.com/stretchr/testify/require"
	griddomain "nofx/domain/grid"
	tradingdomain "nofx/domain/trading"
	"nofx/kernel"
	"nofx/store"
	"sync/atomic"
	"testing"
)

type safetyStub struct {
	*executionStub
	positions                    []map[string]any
	queryErr, cancelErr, exitErr error
	flatAfterClose               bool
	shorts                       []float64
	calls                        atomic.Int32
	ready, release               chan struct{}
}

func (s *safetyStub) GetPositions() ([]map[string]any, error) {
	if s.ready != nil {
		s.ready <- struct{}{}
		<-s.release
	}
	if s.flatAfterClose && len(s.shorts) > 0 {
		return nil, nil
	}
	return s.positions, s.queryErr
}
func (s *safetyStub) CancelAllOrders(string) error { return s.cancelErr }
func (s *safetyStub) CloseShort(_ string, q float64) (map[string]any, error) {
	s.shorts = append(s.shorts, q)
	return nil, s.exitErr
}
func (s *safetyStub) PlaceLimitOrder(r *LimitOrderRequest) (*LimitOrderResult, error) {
	return &LimitOrderResult{OrderID: fmt.Sprint(s.calls.Add(1)), Quantity: r.Quantity, Status: "NEW"}, nil
}
func (s *safetyStub) OpenLong(string, float64, int) (map[string]any, error) {
	s.calls.Add(1)
	return map[string]any{"client_order_index": int64(33), "status": "submitted", "quantity": 1.0}, errors.New("lookup timeout")
}
func (s *safetyStub) OpenShort(string, float64, int) (map[string]any, error) {
	s.calls.Add(1)
	return map[string]any{"client_order_index": int64(33), "status": "pending_confirmation", "quantity": 1.0}, errors.New("lost acknowledgement")
}
func safetyTrader() (*AutoTrader, *safetyStub) {
	s := &safetyStub{executionStub: &executionStub{}, positions: []map[string]any{{"symbol": "BTC", "side": "short", "positionAmt": 0.6, "markPrice": 100.0}}}
	at := executionTrader(s)
	at.config.StrategyConfig.GridConfig.Symbol = "BTCUSDT"
	return at, s
}

func TestSafetyGridExposure(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*safetyStub)
	}{
		{"bare ticker", func(*safetyStub) {}},
		{"query failure", func(s *safetyStub) { s.queryErr = errors.New("timeout") }},
		{"invalid price", func(s *safetyStub) { s.positions[0]["markPrice"] = 0.0 }},
		{"hedged legs", func(s *safetyStub) {
			s.positions[0]["positionAmt"] = 0.3
			s.positions = append(s.positions, map[string]any{"symbol": "BTC-USDT-SWAP", "positionAmt": -0.3, "entryPrice": "100"})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			at, s := safetyTrader()
			tc.setup(s)
			d := &kernel.Decision{Symbol: "BTCUSDT", Price: 100, Quantity: 0.5}
			require.Error(t, at.placeGridLimitOrder(d, "BUY"))
			require.Zero(t, s.calls.Load())
			require.False(t, at.gridState.Levels[0].HasWorkingEntry())
			s.queryErr = nil
			s.positions = []map[string]any{{"symbol": "BTCUSDC", "positionAmt": 1.0, "markPrice": 100.0}}
			require.NoError(t, at.placeGridLimitOrder(d, "BUY"))
		})
	}
}
func TestSafetyConcurrentGridBudget(t *testing.T) {
	at, s := safetyTrader()
	at.config.StrategyConfig.GridConfig.GridCount = 2
	at.gridState.Levels = append(at.gridState.Levels, kernel.GridLevelInfo{Price: 100})
	s.ready = make(chan struct{}, 2)
	s.release = make(chan struct{})
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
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
		at, s := safetyTrader()
		s.flatAfterClose = true
		s.positions = append(s.positions, map[string]any{"symbol": "ETH", "positionAmt": 2.0})
		require.NoError(t, at.emergencyExit("drawdown"))
		require.Equal(t, []float64{0.6}, s.shorts)
		require.Empty(t, s.closes)
		require.True(t, at.gridState.IsPaused)
	})
	t.Run("failures and remaining exposure", func(t *testing.T) {
		at, s := safetyTrader()
		s.cancelErr = errors.New("cancel timeout")
		s.exitErr = errors.New("close rejected")
		err := at.emergencyExit("drawdown")
		require.ErrorIs(t, err, s.cancelErr)
		require.ErrorIs(t, err, s.exitErr)
		require.ErrorContains(t, err, "still has")
		require.True(t, at.gridState.IsPaused)
	})
	t.Run("unconfirmed flat", func(t *testing.T) {
		at, _ := safetyTrader()
		require.ErrorContains(t, at.emergencyExit("drawdown"), "still has")
	})
	t.Run("position query failed", func(t *testing.T) {
		at, s := safetyTrader()
		s.queryErr = errors.New("account timeout")
		require.ErrorIs(t, at.emergencyExit("drawdown"), s.queryErr)
	})
}

func TestSafetyStopBeforeModelFailure(t *testing.T) {
	at, s := safetyTrader()
	at.isRunning = true
	at.gridState.IsInitialized = true
	at.config.StrategyConfig.GridConfig.StopLossPct = 5
	at.gridState.Levels[0] = kernel.GridLevelInfo{State: "pending_confirmation", ClientOrderIndex: 44, OrderQuantity: 1, Price: 100, Side: "buy"}
	s.lookup = &LimitOrderResult{OrderID: "12", ClientOrderIndex: 44, Status: "FILLED", ExecutedQty: 1, AvgPrice: 100}
	s.closeResult = map[string]any{"status": "FILLED", "executedQty": 1.0}
	offline := errors.New("model offline")
	for i := 0; i < 2; i++ {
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
			at, s := safetyTrader()
			d := &kernel.Decision{Symbol: "BTCUSDT", StopLoss: 80, TakeProfit: 120}
			action := &store.DecisionAction{Quantity: 1}
			require.Error(t, at.submitOpen(d, action, side))
			at.reconcilePendingOpens()
			d.Symbol = "BTC-PERP"
			require.ErrorContains(t, at.submitOpen(d, action, side), "awaiting confirmation")
			require.Equal(t, int32(1), s.calls.Load())
			s.lookup = &LimitOrderResult{OrderID: "55", ClientOrderIndex: 33, Status: "NEW"}
			at.reconcilePendingOpens()
			require.Empty(t, s.protections)
			s.lookup.Status = "CANCELED"
			s.lookup.ExecutedQty = 0.4
			at.reconcilePendingOpens()
			at.reconcilePendingOpens()
			require.Empty(t, at.pendingOpens)
			require.Equal(t, []float64{0.4, 0.4}, s.protections)
			require.Contains(t, at.positionFirstSeenTime, "BTCUSDT_"+side)
		})
	}
	t.Run("zero fill releases reservation", func(t *testing.T) {
		at, s := safetyTrader()
		require.Error(t, at.submitOpen(&kernel.Decision{Symbol: "BTC"}, &store.DecisionAction{Quantity: 1}, "long"))
		s.lookup = &LimitOrderResult{OrderID: "55", ClientOrderIndex: 33, Status: "CANCELED"}
		at.reconcilePendingOpens()
		require.Empty(t, at.pendingOpens)
		require.Empty(t, s.protections)
	})
}

func TestSafetyFillDuringExposureQuery(t *testing.T) {
	at, s := safetyTrader()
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
