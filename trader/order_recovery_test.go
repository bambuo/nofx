package trader

import (
	"context"
	"errors"
	"fmt"
	"testing"

	tradingdomain "nofx/domain/trading"
	"nofx/kernel"
	"nofx/store"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type recoveryStub struct {
	*safetyStub
	priceCalls, freshCalls int
	fresh                  []tradingdomain.PositionSnapshot
	accepted               *tradingdomain.OrderReport
	openErr                error
}

func (s *recoveryStub) SubmitOrder(ctx context.Context, intent tradingdomain.OrderIntent) (tradingdomain.OrderReport, error) {
	if intent.Effect == tradingdomain.EffectOpen && intent.Type == tradingdomain.OrderTypeLimit {
		s.request = intent
		count := s.calls.Add(1)
		report := s.placed
		if report.VenueOrderID == "" {
			report.VenueOrderID = fmt.Sprint(count)
		}
		report.Instrument = intent.Instrument
		report.Effect = intent.Effect
		report.PositionSide = intent.PositionSide
		report.Side = intent.Side
		report.State = tradingdomain.OrderFilled
		report.FilledQuantity = intent.Quantity
		report.RequestedQuantity = intent.Quantity
		report.AverageFillPrice = intent.Price
		report.LimitPrice = intent.Price
		return report, nil
	}
	if intent.Effect == tradingdomain.EffectOpen && intent.Type == tradingdomain.OrderTypeMarket {
		if s.accepted != nil {
			s.calls.Add(1)
			report := *s.accepted
			if report.Instrument.Venue == "" {
				report.Instrument = intent.Instrument
			}
			if report.Effect == "" {
				report.Effect = intent.Effect
			}
			if report.PositionSide == "" {
				report.PositionSide = intent.PositionSide
			}
			if report.Side == "" {
				report.Side = intent.Side
			}
			if report.RequestedQuantity.IsZero() {
				report.RequestedQuantity = intent.Quantity
			}
			return report, s.openErr
		}
		return s.safetyStub.SubmitOrder(ctx, intent)
	}
	return s.safetyStub.SubmitOrder(ctx, intent)
}

func (s *recoveryStub) MarketPrice(_ context.Context, _ tradingdomain.InstrumentID) (tradingdomain.Price, error) {
	s.priceCalls++
	if s.priceErr != nil {
		return tradingdomain.Price{}, s.priceErr
	}
	return tradingdomain.NewPrice(decimalFromInt(90))
}

func (s *recoveryStub) Positions(context.Context) ([]tradingdomain.PositionSnapshot, error) {
	s.freshCalls++
	return s.fresh, s.queryErr
}

func recoveryTrader(t *testing.T) (*AutoTrader, *recoveryStub) {
	t.Helper()
	at, base := safetyTrader(t)
	s := &recoveryStub{safetyStub: base, fresh: append([]tradingdomain.PositionSnapshot(nil), base.positions...)}
	at.execution = s
	return at, s
}

func decimalFromInt(value int64) decimal.Decimal {
	return decimal.NewFromInt(value)
}

func TestRecoveryProtectionRetry(t *testing.T) {
	for _, failed := range []string{"stop", "profit"} {
		t.Run(failed, func(t *testing.T) {
			at, s := recoveryTrader(t)
			d := &kernel.Decision{Symbol: "BTCUSDT", StopLoss: 110, TakeProfit: 80}
			require.Error(t, at.submitOpen(d, &store.DecisionAction{Quantity: 1}, "short"))
			s.lookup = &tradingdomain.OrderReport{ClientOrderIndex: 33, VenueOrderID: "42", State: tradingdomain.OrderFilled, FilledQuantity: testQuantity(t, "0.6"), RequestedQuantity: testQuantity(t, "1")}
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
			at, s := recoveryTrader(t)
			at.config.StrategyConfig.GridConfig.GridCount = 2
			at.gridState.Levels = append(at.gridState.Levels, kernel.GridLevelInfo{Price: 100})
			place := func(i int, qty float64) error {
				return at.placeGridLimitOrder(&kernel.Decision{Symbol: "BTCUSDT", Price: 100, Quantity: qty, LevelIndex: i}, "SELL")
			}
			require.NoError(t, place(0, 0.3))
			if mode == "caught up" {
				s.fresh = []tradingdomain.PositionSnapshot{testPosition(t, "BTC", tradingdomain.PositionShort, "0.9", "100")}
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
			at, s := recoveryTrader(t)
			cfg := at.config.StrategyConfig.GridConfig
			cfg.StopLossPct = 5
			l := &at.gridState.Levels[0]
			*l = kernel.GridLevelInfo{State: "filled", Side: "buy", PositionSize: 1, PositionEntry: 100}
			s.closeReport = tradingdomain.OrderReport{VenueOrderID: "42", State: tradingdomain.OrderOpen}
			if mode == "missing quantity" {
				s.closeReport.State = tradingdomain.OrderFilled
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
			s.statuses = map[string]tradingdomain.OrderReport{
				"42": {VenueOrderID: "42", State: tradingdomain.OrderFilled},
			}
			at.checkAndExecuteStopLoss()
			require.Equal(t, 1.0, l.PositionSize)
			require.Equal(t, "42", l.CloseOrderID)
			s.statuses["42"] = tradingdomain.OrderReport{
				VenueOrderID: "42", State: tradingdomain.OrderCanceled,
				FilledQuantity: testQuantity(t, "0.4"), AverageFillPrice: testPrice(t, "95"),
			}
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
	at, s := recoveryTrader(t)
	s.stopErr = ambiguousProtection{errors.New("missing response")}
	instrument, _ := tradingdomain.NewInstrumentID("unknown", "BTCUSDT")
	report := tradingdomain.OrderReport{
		VenueOrderID: "13", Instrument: instrument, State: tradingdomain.OrderFilled,
		FilledQuantity: testQuantity(t, "0.6"), AverageFillPrice: testPrice(t, "100"), RequestedQuantity: testQuantity(t, "1"),
	}
	err := at.finishOpen(report, &kernel.Decision{Symbol: "BTCUSDT", StopLoss: 110, TakeProfit: 80}, &store.DecisionAction{}, "short")
	require.Error(t, err)
	s.stopErr = nil
	at.reconcilePendingOpens()
	require.NotEmpty(t, at.pendingOpens)
	s.lookup = &tradingdomain.OrderReport{ClientOrderIndex: 98, VenueOrderID: "14", State: tradingdomain.OrderOpen}
	at.reconcilePendingOpens()
	require.Empty(t, at.pendingOpens)
	require.Equal(t, 1, s.stopCalls)
	require.Equal(t, 1, s.profitCalls)
}

func TestRecoveryUnsupportedProtection(t *testing.T) {
	at, s := recoveryTrader(t)
	s.stopErr = errors.Join(errors.New("spot exchange"), tradingdomain.ErrProtectionUnsupported)
	s.profitErr = errors.Join(errors.New("spot exchange"), tradingdomain.ErrProtectionUnsupported)
	instrument, _ := tradingdomain.NewInstrumentID("unknown", "BTCUSDT")
	report := tradingdomain.OrderReport{
		VenueOrderID: "13", Instrument: instrument, State: tradingdomain.OrderFilled,
		FilledQuantity: testQuantity(t, "0.6"), AverageFillPrice: testPrice(t, "100"), RequestedQuantity: testQuantity(t, "1"),
	}
	err := at.finishOpen(report, &kernel.Decision{Symbol: "BTCUSDT", StopLoss: 110, TakeProfit: 80}, &store.DecisionAction{}, "short")
	require.NoError(t, err)
	require.Empty(t, at.pendingOpens)
	at.reconcilePendingOpens()
	require.Equal(t, 1, s.stopCalls)
	require.Equal(t, 1, s.profitCalls)
}

func TestRecoveryOpenByOrderID(t *testing.T) {
	at, s := recoveryTrader(t)
	s.accepted = &tradingdomain.OrderReport{VenueOrderID: "88", State: tradingdomain.OrderOpen, RequestedQuantity: testQuantity(t, "0.4")}
	require.ErrorContains(t, at.submitOpen(&kernel.Decision{Symbol: "BTCUSDT"}, &store.DecisionAction{Quantity: 0.39}, "long"), "awaiting confirmation")
	require.Len(t, at.pendingOpens, 1)
	s.accepted = nil
	s.statuses = map[string]tradingdomain.OrderReport{
		"88": {VenueOrderID: "99", State: tradingdomain.OrderFilled, FilledQuantity: testQuantity(t, "0.4"), AverageFillPrice: testPrice(t, "100")},
	}
	at.reconcilePendingOpens()
	require.NotEmpty(t, at.pendingOpens)
	s.statuses["88"] = tradingdomain.OrderReport{VenueOrderID: "88", State: tradingdomain.OrderPartiallyFilled, FilledQuantity: testQuantity(t, "0.2"), AverageFillPrice: testPrice(t, "100")}
	at.reconcilePendingOpens()
	require.NotEmpty(t, at.pendingOpens)
	require.Empty(t, s.protections)
	s.statuses["88"] = tradingdomain.OrderReport{VenueOrderID: "88", State: tradingdomain.OrderFilled, FilledQuantity: testQuantity(t, "0.4"), AverageFillPrice: testPrice(t, "100")}
	at.reconcilePendingOpens()
	at.reconcilePendingOpens()
	require.Empty(t, at.pendingOpens)
	require.Equal(t, []float64{0.4}, s.stopQtys)
	require.Equal(t, []float64{0.4}, s.profitQtys)
	require.Equal(t, int32(1), s.calls.Load())
}

func TestRecoveryTerminalFillWithExchangeError(t *testing.T) {
	at, s := recoveryTrader(t)
	s.accepted = &tradingdomain.OrderReport{VenueOrderID: "88", State: tradingdomain.OrderFilled, FilledQuantity: testQuantity(t, "0.4"), AverageFillPrice: testPrice(t, "100")}
	s.openErr = errors.New("cleanup warning")
	require.ErrorContains(t, at.submitOpen(&kernel.Decision{Symbol: "BTCUSDT"}, &store.DecisionAction{Quantity: 0.5}, "long"), "cleanup warning")
	require.Empty(t, at.pendingOpens)
	require.Equal(t, []float64{0.4}, s.stopQtys)
	require.Equal(t, []float64{0.4}, s.profitQtys)
}

func TestRecoveryPartialMarketFillProtectsImmediately(t *testing.T) {
	at, s := recoveryTrader(t)
	s.accepted = &tradingdomain.OrderReport{VenueOrderID: "88", State: tradingdomain.OrderPartiallyFilled, FilledQuantity: testQuantity(t, "0.4"), AverageFillPrice: testPrice(t, "100")}
	require.NoError(t, at.submitOpen(&kernel.Decision{Symbol: "BTCUSDT"}, &store.DecisionAction{Quantity: 0.5}, "long"))
	require.Empty(t, at.pendingOpens)
	require.Equal(t, []float64{0.4}, s.stopQtys)
	require.Equal(t, []float64{0.4}, s.profitQtys)
}

func TestRecoveryProtectionKeepsPendingDuringPositionDelay(t *testing.T) {
	at, s := recoveryTrader(t)
	s.stopErr = errors.New("temporary rejection")
	instrument, _ := tradingdomain.NewInstrumentID("unknown", "BTCUSDT")
	report := tradingdomain.OrderReport{
		VenueOrderID: "13", Instrument: instrument, State: tradingdomain.OrderFilled,
		FilledQuantity: testQuantity(t, "0.6"), AverageFillPrice: testPrice(t, "100"), RequestedQuantity: testQuantity(t, "1"),
	}
	require.Error(t, at.finishOpen(report, &kernel.Decision{Symbol: "BTCUSDT", StopLoss: 110, TakeProfit: 80}, &store.DecisionAction{}, "short"))
	require.Len(t, at.pendingOpens, 1)
	s.fresh = nil
	at.reconcilePendingOpens()
	require.Len(t, at.pendingOpens, 1, "one empty snapshot must not discard protection")
	s.stopErr = nil
	s.fresh = []tradingdomain.PositionSnapshot{testPosition(t, "BTC", tradingdomain.PositionShort, "0.6", "100")}
	at.reconcilePendingOpens()
	require.Empty(t, at.pendingOpens)
	require.Equal(t, []float64{0.6, 0.6}, s.stopQtys)
	require.Equal(t, []float64{0.6}, s.profitQtys)
}

func TestRecoveryProtectionClearsAfterConfirmedAbsence(t *testing.T) {
	at, s := recoveryTrader(t)
	s.stopErr = errors.New("temporary rejection")
	instrument, _ := tradingdomain.NewInstrumentID("unknown", "BTCUSDT")
	report := tradingdomain.OrderReport{
		VenueOrderID: "13", Instrument: instrument, State: tradingdomain.OrderFilled,
		FilledQuantity: testQuantity(t, "0.6"), AverageFillPrice: testPrice(t, "100"), RequestedQuantity: testQuantity(t, "1"),
	}
	require.Error(t, at.finishOpen(report, &kernel.Decision{Symbol: "BTCUSDT", StopLoss: 110, TakeProfit: 80}, &store.DecisionAction{}, "short"))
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
	at, s := recoveryTrader(t)
	s.accepted = &tradingdomain.OrderReport{VenueOrderID: "88", State: tradingdomain.OrderOpen, RequestedQuantity: testQuantity(t, "0.5")}
	require.ErrorContains(t, at.submitOpen(&kernel.Decision{Symbol: "BTCUSDT"}, &store.DecisionAction{Quantity: 0.5}, "long"), "awaiting confirmation")
	s.accepted = nil
	s.statuses = map[string]tradingdomain.OrderReport{
		"88": {VenueOrderID: "88", State: tradingdomain.OrderFilled, FilledQuantity: testQuantity(t, "0"), AverageFillPrice: testPrice(t, "100")},
	}
	at.reconcilePendingOpens()
	require.Empty(t, at.pendingOpens)
	require.Equal(t, []float64{0.5}, s.stopQtys)
	require.Equal(t, []float64{0.5}, s.profitQtys)
}

func TestRecoveryRejectedOpenWithoutFillIsNotTreatedAsOpened(t *testing.T) {
	at, s := recoveryTrader(t)
	s.accepted = &tradingdomain.OrderReport{VenueOrderID: "88", State: tradingdomain.OrderCanceled, RequestedQuantity: testQuantity(t, "0.5")}
	require.ErrorContains(t, at.submitOpen(&kernel.Decision{Symbol: "BTCUSDT"}, &store.DecisionAction{Quantity: 0.5}, "long"), "unconfirmed status")
	require.Empty(t, at.pendingOpens)
	require.Zero(t, s.stopCalls+s.profitCalls)
	require.Equal(t, int32(1), s.calls.Load())
}
