package trader

import (
	"errors"
	tradertypes "nofx/trader/types"
	"testing"

	"github.com/stretchr/testify/require"
	"nofx/kernel"
	"nofx/store"
)

type recoveryStub struct {
	*safetyStub
	stopCalls, profitCalls, priceCalls, freshCalls int
	stopErr, profitErr, priceErr                   error
	fresh                                          []map[string]any
	stopQtys, profitQtys                           []float64
	accepted                                       map[string]any
	openErr                                        error
}

func (s *recoveryStub) OpenLong(symbol string, qty float64, leverage int) (map[string]any, error) {
	if s.accepted != nil {
		s.calls.Add(1)
		return s.accepted, s.openErr
	}
	return s.safetyStub.OpenLong(symbol, qty, leverage)
}

func (s *recoveryStub) SetStopLoss(_ string, _ string, qty, _ float64) error {
	s.stopCalls++
	s.stopQtys = append(s.stopQtys, qty)
	return s.stopErr
}
func (s *recoveryStub) SetTakeProfit(_ string, _ string, qty, _ float64) error {
	s.profitCalls++
	s.profitQtys = append(s.profitQtys, qty)
	return s.profitErr
}
func (s *recoveryStub) GetMarketPrice(string) (float64, error) { s.priceCalls++; return 90, s.priceErr }
func (s *recoveryStub) GetFreshPositions() ([]map[string]any, error) {
	s.freshCalls++
	return s.fresh, s.queryErr
}
func (s *recoveryStub) PlaceLimitOrder(r *LimitOrderRequest) (*LimitOrderResult, error) {
	result, err := s.safetyStub.PlaceLimitOrder(r)
	result.Status = "FILLED"
	result.ExecutedQty = r.Quantity
	result.AvgPrice = r.Price
	return result, err
}
func recoveryTrader() (*AutoTrader, *recoveryStub) {
	at, base := safetyTrader()
	s := &recoveryStub{safetyStub: base, fresh: base.positions}
	at.execution = newLegacyVenue(s, "unknown")
	return at, s
}

func TestRecoveryProtectionRetry(t *testing.T) {
	for _, failed := range []string{"stop", "profit"} {
		t.Run(failed, func(t *testing.T) {
			at, s := recoveryTrader()
			d := &kernel.Decision{Symbol: "BTCUSDT", StopLoss: 110, TakeProfit: 80}
			require.Error(t, at.submitOpen(d, &store.DecisionAction{Quantity: 1}, "short"))
			s.lookup = &LimitOrderResult{ClientOrderIndex: 33, OrderID: "42", Status: "FILLED", ExecutedQty: 0.6}
			if failed == "stop" {
				s.stopErr = errors.New("rejected")
			} else {
				s.profitErr = errors.New("rejected")
			}
			at.reconcilePendingOpens()
			require.ErrorContains(t, at.submitOpen(d, &store.DecisionAction{Quantity: 1}, "short"), "awaiting")
			s.lookup = nil
			s.stopErr = nil
			s.profitErr = nil
			at.reconcilePendingOpens()
			at.reconcilePendingOpens()
			require.Empty(t, at.pendingOpens)
			require.Equal(t, int32(1), s.calls.Load())
			if failed == "stop" {
				require.Equal(t, 2, s.stopCalls)
				require.Equal(t, 1, s.profitCalls)
			} else {
				require.Equal(t, 1, s.stopCalls)
				require.Equal(t, 2, s.profitCalls)
			}
		})
	}
}
func TestRecoverySerialGridExposure(t *testing.T) {
	for _, mode := range []string{"stale", "caught up", "refresh failure"} {
		t.Run(mode, func(t *testing.T) {
			at, s := recoveryTrader()
			at.config.StrategyConfig.GridConfig.GridCount = 2
			at.gridState.Levels = append(at.gridState.Levels, kernel.GridLevelInfo{Price: 100})
			place := func(i int, qty float64) error {
				return at.placeGridLimitOrder(&kernel.Decision{Symbol: "BTCUSDT", Price: 100, Quantity: qty, LevelIndex: i}, "SELL")
			}
			require.NoError(t, place(0, 0.3))
			if mode == "caught up" {
				s.fresh = []map[string]any{{"symbol": "BTC", "side": "short", "positionAmt": 0.9, "markPrice": 100.0}}
			}
			if mode == "refresh failure" {
				s.queryErr = errors.New("timeout")
			}
			require.Error(t, place(1, 0.3))
			require.Equal(t, int32(1), s.calls.Load())
			require.Equal(t, 2, s.freshCalls)
			if mode == "caught up" {
				require.NoError(t, place(1, 0.1))
			}
		})
	}
}
func TestRecoveryUnconfirmedClose(t *testing.T) {
	for _, mode := range []string{"offline", "disabled", "missing quantity"} {
		t.Run(mode, func(t *testing.T) {
			at, s := recoveryTrader()
			cfg := at.config.StrategyConfig.GridConfig
			cfg.StopLossPct = 5
			l := &at.gridState.Levels[0]
			*l = kernel.GridLevelInfo{State: "filled", Side: "buy", PositionSize: 1, PositionEntry: 100}
			s.closeResult = map[string]any{"orderId": "42", "status": "NEW"}
			if mode == "missing quantity" {
				s.closeResult["status"] = "FILLED"
			}
			at.checkAndExecuteStopLoss()
			require.Equal(t, "42", l.CloseOrderID)
			require.Equal(t, 1.0, l.PositionSize)
			if mode == "offline" {
				s.priceErr = errors.New("offline")
			}
			if mode == "disabled" {
				cfg.StopLossPct = 0
			}
			s.statuses = map[string]map[string]any{"42": {"status": "FILLED"}}
			at.checkAndExecuteStopLoss()
			require.Equal(t, 1.0, l.PositionSize)
			require.Equal(t, "42", l.CloseOrderID)
			s.statuses["42"] = map[string]any{"status": "CANCELED", "executedQty": 0.4, "avgPrice": 95.0}
			at.checkAndExecuteStopLoss()
			require.Equal(t, 0.6, l.PositionSize)
			require.Empty(t, l.CloseOrderID)
			require.Equal(t, []float64{1}, s.closes)
			require.Equal(t, -2.0, at.gridState.TotalProfit)
		})
	}
}

type ambiguousProtection struct{ error }

func (ambiguousProtection) PendingClientIndex() int64 { return 98 }
func TestRecoveryUnknownProtection(t *testing.T) {
	at, s := recoveryTrader()
	s.stopErr = ambiguousProtection{errors.New("missing response")}
	err := at.finishOpen(map[string]any{"orderId": "13", "executedQty": 0.6}, &kernel.Decision{Symbol: "BTCUSDT", StopLoss: 110, TakeProfit: 80}, &store.DecisionAction{}, "short")
	require.Error(t, err)
	s.stopErr = nil
	at.reconcilePendingOpens()
	require.NotEmpty(t, at.pendingOpens)
	s.lookup = &LimitOrderResult{ClientOrderIndex: 98, OrderID: "14", Status: "NEW"}
	at.reconcilePendingOpens()
	require.Empty(t, at.pendingOpens)
	require.Equal(t, 1, s.stopCalls)
	require.Equal(t, 1, s.profitCalls)
}

func TestRecoveryUnsupportedProtection(t *testing.T) {
	at, s := recoveryTrader()
	s.stopErr = errors.Join(errors.New("spot exchange"), tradertypes.ErrProtectionUnsupported)
	s.profitErr = errors.Join(errors.New("spot exchange"), tradertypes.ErrProtectionUnsupported)
	err := at.finishOpen(map[string]any{"orderId": "13", "executedQty": 0.6}, &kernel.Decision{Symbol: "BTCUSDT", StopLoss: 110, TakeProfit: 80}, &store.DecisionAction{}, "short")
	require.NoError(t, err)
	require.Empty(t, at.pendingOpens)
	at.reconcilePendingOpens()
	require.Equal(t, 1, s.stopCalls)
	require.Equal(t, 1, s.profitCalls)
}

func TestRecoveryOpenByOrderID(t *testing.T) {
	at, s := recoveryTrader()
	s.accepted = map[string]any{"orderId": "88", "status": "NEW", "quantity": 0.4}
	require.ErrorContains(t, at.submitOpen(&kernel.Decision{Symbol: "BTCUSDT"}, &store.DecisionAction{Quantity: 0.39}, "long"), "awaiting confirmation")
	require.Len(t, at.pendingOpens, 1)
	s.accepted = nil
	s.statuses = map[string]map[string]any{
		"88": {"orderId": "99", "status": "FILLED", "executedQty": 0.4, "avgPrice": 100.0},
	}
	at.reconcilePendingOpens()
	require.NotEmpty(t, at.pendingOpens)
	s.statuses["88"] = map[string]any{"orderId": "88", "status": "PARTIALLY_FILLED", "executedQty": 0.2, "avgPrice": 100.0}
	at.reconcilePendingOpens()
	require.NotEmpty(t, at.pendingOpens)
	require.Empty(t, s.protections)
	s.statuses["88"] = map[string]any{"orderId": "88", "status": "FILLED", "executedQty": 0.4, "avgPrice": 100.0}
	at.reconcilePendingOpens()
	at.reconcilePendingOpens()
	require.Empty(t, at.pendingOpens)
	require.Equal(t, []float64{0.4}, s.stopQtys)
	require.Equal(t, []float64{0.4}, s.profitQtys)
	require.Equal(t, int32(1), s.calls.Load())
}

func TestRecoveryTerminalFillWithExchangeError(t *testing.T) {
	at, s := recoveryTrader()
	s.accepted = map[string]any{"orderId": "88", "status": "FILLED", "executedQty": 0.4, "avgPrice": 100.0}
	s.openErr = errors.New("cleanup warning")
	require.ErrorContains(t, at.submitOpen(&kernel.Decision{Symbol: "BTCUSDT"}, &store.DecisionAction{Quantity: 0.5}, "long"), "cleanup warning")
	require.Empty(t, at.pendingOpens)
	require.Equal(t, []float64{0.4}, s.stopQtys)
	require.Equal(t, []float64{0.4}, s.profitQtys)
}

func TestRecoveryPartialMarketFillProtectsImmediately(t *testing.T) {
	at, s := recoveryTrader()
	s.accepted = map[string]any{"orderId": "88", "status": "PARTIALLY_FILLED", "executedQty": 0.4, "avgPrice": 100.0}
	require.NoError(t, at.submitOpen(&kernel.Decision{Symbol: "BTCUSDT"}, &store.DecisionAction{Quantity: 0.5}, "long"))
	require.Empty(t, at.pendingOpens)
	require.Equal(t, []float64{0.4}, s.stopQtys)
	require.Equal(t, []float64{0.4}, s.profitQtys)
}

func TestRecoveryProtectionKeepsPendingDuringPositionDelay(t *testing.T) {
	at, s := recoveryTrader()
	s.stopErr = errors.New("temporary rejection")
	require.Error(t, at.finishOpen(map[string]any{"orderId": "13", "executedQty": 0.6, "avgPrice": 100.0}, &kernel.Decision{Symbol: "BTCUSDT", StopLoss: 110, TakeProfit: 80}, &store.DecisionAction{}, "short"))
	require.Len(t, at.pendingOpens, 1)
	s.fresh = nil
	at.reconcilePendingOpens()
	require.Len(t, at.pendingOpens, 1, "one empty snapshot must not discard protection")
	s.stopErr = nil
	s.fresh = []map[string]any{{"symbol": "BTC", "side": "short", "positionAmt": 0.6}}
	at.reconcilePendingOpens()
	require.Empty(t, at.pendingOpens)
	require.Equal(t, []float64{0.6, 0.6}, s.stopQtys)
	require.Equal(t, []float64{0.6}, s.profitQtys)
}

func TestRecoveryProtectionClearsAfterConfirmedAbsence(t *testing.T) {
	at, s := recoveryTrader()
	s.stopErr = errors.New("temporary rejection")
	require.Error(t, at.finishOpen(map[string]any{"orderId": "13", "executedQty": 0.6, "avgPrice": 100.0}, &kernel.Decision{Symbol: "BTCUSDT", StopLoss: 110, TakeProfit: 80}, &store.DecisionAction{}, "short"))
	s.fresh = nil
	for i := 0; i < protectionAbsentChecks; i++ {
		at.reconcilePendingOpens()
	}
	require.Empty(t, at.pendingOpens)
	require.Equal(t, 1, s.stopCalls)
}

func TestGridExposureLeaseExpiresAfterRepeatedFreshSnapshots(t *testing.T) {
	g := &GridState{exposureFloor: [2]float64{0, 0.9}, awaitingSnapshot: [2]bool{false, true}}
	sizes := [2]float64{0, 0.6}
	for i := 1; i < exposureFreshConfirmations; i++ {
		require.InDelta(t, 90.0, g.exposureLocked(sizes, 100, 100), 1e-9)
		require.True(t, g.awaitingSnapshot[1])
	}
	require.InDelta(t, 60.0, g.exposureLocked(sizes, 100, 100), 1e-9)
	require.False(t, g.awaitingSnapshot[1])
	require.Equal(t, 0.6, g.exposureFloor[1])
}

func TestRecoveryFilledOpenWithoutReportedQuantityUsesSubmitted(t *testing.T) {
	at, s := recoveryTrader()
	s.accepted = map[string]any{"orderId": "88", "status": "NEW", "quantity": 0.5}
	require.ErrorContains(t, at.submitOpen(&kernel.Decision{Symbol: "BTCUSDT"}, &store.DecisionAction{Quantity: 0.5}, "long"), "awaiting confirmation")
	s.accepted = nil
	s.statuses = map[string]map[string]any{
		"88": {"orderId": "88", "status": "FILLED", "executedQty": 0.0, "avgPrice": 100.0},
	}
	at.reconcilePendingOpens()
	require.Empty(t, at.pendingOpens)
	require.Equal(t, []float64{0.5}, s.stopQtys)
	require.Equal(t, []float64{0.5}, s.profitQtys)
}

func TestRecoveryRejectedOpenWithoutFillIsNotTreatedAsOpened(t *testing.T) {
	at, s := recoveryTrader()
	s.accepted = map[string]any{"orderId": "88", "status": "CANCELED", "executedQty": 0.0, "quantity": 0.5}
	require.ErrorContains(t, at.submitOpen(&kernel.Decision{Symbol: "BTCUSDT"}, &store.DecisionAction{Quantity: 0.5}, "long"), "unconfirmed status")
	require.Empty(t, at.pendingOpens)
	require.Zero(t, s.stopCalls+s.profitCalls)
	require.Equal(t, int32(1), s.calls.Load())
}
