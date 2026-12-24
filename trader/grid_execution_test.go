package trader

import (
	"errors"
	"testing"

	griddomain "nofx/domain/grid"
	"nofx/kernel"
	"nofx/store"

	"github.com/stretchr/testify/require"
)

type executionStub struct {
	GridTrader
	placed      LimitOrderResult
	request     LimitOrderRequest
	statuses    map[string]map[string]any
	closes      []float64
	cancel      string
	closeResult map[string]any
	closeErr    error
	protections []float64
	lookup      *LimitOrderResult
}

func (s *executionStub) GetPositions() ([]map[string]any, error) { return nil, nil }
func (s *executionStub) GetMarketPrice(string) (float64, error)  { return 90, nil }
func (s *executionStub) PlaceLimitOrder(r *LimitOrderRequest) (*LimitOrderResult, error) {
	s.request = *r
	result := s.placed
	return &result, nil
}
func (s *executionStub) GetOrderStatus(_ string, id string) (map[string]any, error) {
	if result, ok := s.statuses[id]; ok {
		return result, nil
	}
	return nil, errors.New("order unavailable")
}
func (s *executionStub) OrderByClientIndex(_ string, id int64) (*LimitOrderResult, error) {
	if s.lookup == nil || s.lookup.ClientOrderIndex != id {
		return nil, errors.New("not yet visible")
	}
	return s.lookup, nil
}
func (s *executionStub) CancelOrder(_ string, id string) error { s.cancel = id; return nil }
func (s *executionStub) CloseLong(_ string, qty float64) (map[string]any, error) {
	s.closes = append(s.closes, qty)
	return s.closeResult, s.closeErr
}
func (s *executionStub) SetStopLoss(_, _ string, qty, _ float64) error {
	s.protections = append(s.protections, qty)
	return nil
}
func (s *executionStub) SetTakeProfit(_, _ string, qty, _ float64) error {
	s.protections = append(s.protections, qty)
	return nil
}

func executionTrader(s LegacyTrader) *AutoTrader {
	cfg := &store.GridStrategyConfig{TotalInvestment: 100, GridCount: 1, Leverage: 1, Symbol: "BTC"}
	return &AutoTrader{execution: newLegacyVenue(s, "unknown"), config: AutoTraderConfig{StrategyConfig: &store.StrategyConfig{GridConfig: cfg}},
		gridState:             &GridState{Levels: []kernel.GridLevelInfo{{Price: 100}}, OrderBook: map[string]int{}},
		positionFirstSeenTime: map[string]int64{}}
}

func TestGridPlacementUsesConfirmedStatusAndCappedSize(t *testing.T) {
	for _, tc := range []struct {
		status              string
		filled, submitted   float64
		state               griddomain.LevelState
		position, remaining float64
	}{
		{"FILLED", 0, 0, griddomain.LevelFilled, 1, 0},
		{"CANCELED", 0, 0, griddomain.LevelEmpty, 0, 0},
		{"CANCELED", 0.4, 1, griddomain.LevelFilled, 0.4, 0},
		{"NEW", 0, 0, griddomain.LevelPending, 0, 1},
		{"NEW", 0, 0.999, griddomain.LevelPending, 0, 0.999},
		{"PARTIALLY_FILLED", 0.4, 1, griddomain.LevelPending, 0.4, 0.6},
	} {
		t.Run(tc.status, func(t *testing.T) {
			stub := &executionStub{placed: LimitOrderResult{OrderID: "11", Status: tc.status, ExecutedQty: tc.filled, Quantity: tc.submitted, AvgPrice: 99}}
			at := executionTrader(stub)
			require.NoError(t, at.placeGridLimitOrder(&kernel.Decision{Symbol: "BTC", Price: 100, Quantity: 2}, "BUY"))
			require.Equal(t, 1.0, stub.request.Quantity)
			l := at.gridState.Levels[0]
			require.Equal(t, tc.state, l.State)
			require.Equal(t, tc.position, l.PositionSize)
			require.Equal(t, tc.remaining, l.OrderQuantity)
			if tc.position > 0 {
				require.Equal(t, 99.0, l.PositionEntry)
			}
			if l.State == griddomain.LevelPending {
				require.Contains(t, at.gridState.OrderBook, "11")
			} else {
				require.Empty(t, at.gridState.OrderBook)
				require.Empty(t, l.OrderID)
			}
		})
	}
}

func TestGridSyncUsesPerOrderCumulativeFills(t *testing.T) {
	s := &executionStub{statuses: map[string]map[string]any{"a": {"status": "PARTIALLY_FILLED", "executedQty": "0.4", "avgPrice": "99"}, "b": {"status": "CANCELED"}}}
	at := executionTrader(s)
	g := at.gridState
	g.Levels = nil
	for i, id := range []string{"a", "b", "c"} {
		g.Levels = append(g.Levels, kernel.GridLevelInfo{OrderID: id, State: "pending", OrderQuantity: 1, Price: 100})
		g.OrderBook[id] = i
	}
	at.syncGridState()
	at.syncGridState()
	require.Equal(t, 0.4, g.Levels[0].PositionSize)
	require.Equal(t, 0.6, g.Levels[0].OrderQuantity)
	require.Equal(t, 99.0, g.Levels[0].PositionEntry)
	require.Equal(t, griddomain.LevelEmpty, g.Levels[1].State)
	require.Equal(t, griddomain.LevelPending, g.Levels[2].State)
	require.NotContains(t, g.OrderBook, "b")
	s.statuses["a"] = map[string]any{"status": "FILLED", "executedQty": 1.0, "avgPrice": 98.5}
	at.syncGridState()
	require.Equal(t, griddomain.LevelFilled, g.Levels[0].State)
	require.Equal(t, 98.5, g.Levels[0].PositionEntry)
	require.Equal(t, 1, g.TotalTrades)
	require.Equal(t, map[string]int{"c": 2}, g.OrderBook)
}

func TestGridStopOnlyRetriesRemainingQuantity(t *testing.T) {
	s := &executionStub{closeResult: map[string]any{"status": "PARTIALLY_FILLED", "executedQty": "0.4", "avgPrice": 95.0}, closeErr: errors.New("partial IOC")}
	at := executionTrader(s)
	at.config.StrategyConfig.GridConfig.StopLossPct = 5
	level := &at.gridState.Levels[0]
	*level = kernel.GridLevelInfo{State: "filled", Side: "buy", PositionEntry: 100, PositionSize: 1}
	at.checkAndExecuteStopLoss()
	require.Equal(t, 0.6, level.PositionSize)
	require.Equal(t, griddomain.LevelFilled, level.State)
	s.closeResult = map[string]any{"status": "FILLED", "executedQty": 0.6}
	s.closeErr = errors.New("cleanup failed after fill")
	at.checkAndExecuteStopLoss()
	at.checkAndExecuteStopLoss()
	require.Equal(t, []float64{1, 0.6}, s.closes)
	require.Equal(t, griddomain.LevelStopped, level.State)
	require.Zero(t, level.PositionSize)
	require.Equal(t, -8.0, at.gridState.DailyPnL)
}

func TestGridStopWaitsForUnconfirmedClose(t *testing.T) {
	s := &executionStub{closeResult: map[string]any{"status": "submitted", "client_order_index": int64(123)}, closeErr: errors.New("timeout")}
	at := executionTrader(s)
	at.config.StrategyConfig.GridConfig.StopLossPct = 5
	at.gridState.Levels[0] = kernel.GridLevelInfo{State: "filled", Side: "buy", PositionEntry: 100, PositionSize: 1}
	at.checkAndExecuteStopLoss()
	at.checkAndExecuteStopLoss()
	s.lookup = &LimitOrderResult{ClientOrderIndex: 123, Status: "CANCELED", ExecutedQty: 0.4}
	at.checkAndExecuteStopLoss()
	require.Equal(t, []float64{1}, s.closes)
	require.Equal(t, 0.6, at.gridState.Levels[0].PositionSize)
}

func TestGridStopIncludesFillDuringCancellation(t *testing.T) {
	s := &executionStub{lookup: &LimitOrderResult{OrderID: "11", ClientOrderIndex: 77, Status: "CANCELED", ExecutedQty: 0.7}, closeResult: map[string]any{"status": "FILLED", "executedQty": 0.7}}
	at := executionTrader(s)
	at.config.StrategyConfig.GridConfig.StopLossPct = 5
	at.gridState.Levels[0] = kernel.GridLevelInfo{State: "pending", OrderID: "11", ClientOrderIndex: 77, Side: "buy", PositionEntry: 100, PositionSize: 0.4, OrderQuantity: 0.6}
	at.gridState.OrderBook["11"] = 0
	at.checkAndExecuteStopLoss()
	require.Equal(t, "11", s.cancel)
	require.Equal(t, []float64{0.7}, s.closes)
	require.Empty(t, at.gridState.OrderBook)
}

func TestPartialOpenProtectsOnlyFilledSize(t *testing.T) {
	for _, side := range []string{"long", "short"} {
		s := &executionStub{}
		at := executionTrader(s)
		record := &store.DecisionAction{Quantity: 1, Price: 100}
		order := map[string]any{"status": "PARTIALLY_FILLED", "orderId": "101", "executedQty": 0.4, "avgPrice": 102.0}
		require.NoError(t, at.finishOpen(order, &kernel.Decision{Symbol: "BTC"}, record, side))
		require.Equal(t, 0.4, record.Quantity)
		require.Equal(t, 102.0, record.Price)
		require.Equal(t, int64(101), record.OrderID)
		require.Equal(t, []float64{0.4, 0.4}, s.protections)
	}
}

func TestGridRebuildKeepsDistinctPositionsAndOutstandingStop(t *testing.T) {
	at := executionTrader(&executionStub{})
	cfg := at.config.StrategyConfig.GridConfig
	cfg.GridCount = 2
	g := at.gridState
	g.LowerPrice = 100
	g.GridSpacing = 10
	g.Levels = []kernel.GridLevelInfo{
		{State: "filled", Side: "sell", PositionSize: 0.4, PositionEntry: 101, CloseClientIndex: 123},
		{State: "filled", Side: "buy", PositionSize: 0.6, PositionEntry: 102},
	}
	at.rebuildGridLevelsLocked(105, cfg)
	require.Equal(t, griddomain.SideSell, g.Levels[0].Side)
	require.Equal(t, int64(123), g.Levels[0].CloseClientIndex)
	require.Equal(t, 0.4, g.Levels[0].PositionSize)
	require.Equal(t, 0.6, g.Levels[1].PositionSize)
	require.Equal(t, griddomain.SideBuy, g.Levels[1].Side)
	require.Error(t, at.placeGridLimitOrder(&kernel.Decision{Symbol: "BTC", Price: 100, Quantity: 1}, "BUY"))
}

func TestGridCancelDoesNotClearUnconfirmedFill(t *testing.T) {
	s := &executionStub{}
	at := executionTrader(s)
	at.gridState.Levels[0] = kernel.GridLevelInfo{State: "pending", OrderID: "11", ClientOrderIndex: 77, Side: "buy", PositionEntry: 100, PositionSize: 0.4, OrderQuantity: 0.6}
	at.gridState.OrderBook["11"] = 0
	require.Error(t, at.cancelGridOrder(&kernel.Decision{Symbol: "BTC", OrderID: "11"}))
	require.Equal(t, 0.4, at.gridState.Levels[0].PositionSize)
	require.Equal(t, 0.6, at.gridState.Levels[0].OrderQuantity)
	require.Contains(t, at.gridState.OrderBook, "11")
}
