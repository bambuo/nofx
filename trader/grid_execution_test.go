package trader

import (
	"context"
	"errors"
	"fmt"
	"testing"

	griddomain "nofx/domain/grid"
	tradingdomain "nofx/domain/trading"
	"nofx/kernel"
	"nofx/store"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type executionStub struct {
	account      tradingdomain.AccountSnapshot
	accountErr   error
	positions    []tradingdomain.PositionSnapshot
	positionsErr error
	price        tradingdomain.Price
	priceErr     error

	placed     tradingdomain.OrderReport
	placedErr  error
	request    tradingdomain.OrderIntent
	submitHook func(context.Context, tradingdomain.OrderIntent) (tradingdomain.OrderReport, error)

	statuses  map[string]tradingdomain.OrderReport
	orderErr  error
	lookup    *tradingdomain.OrderReport
	lookupErr error

	closeReport tradingdomain.OrderReport
	closeErr    error
	closes      []float64

	protectReport tradingdomain.OrderReport
	protectErr    error
	protections   []float64
	stopQtys      []float64
	profitQtys    []float64
	stopCalls     int
	profitCalls   int
	stopErr       error
	profitErr     error

	cancel    string
	cancelErr error
}

func testQuantity(t *testing.T, value string) tradingdomain.Quantity {
	t.Helper()
	quantity, err := tradingdomain.NewQuantity(decimal.RequireFromString(value))
	require.NoError(t, err)
	return quantity
}

func testPrice(t *testing.T, value string) tradingdomain.Price {
	t.Helper()
	price, err := tradingdomain.NewPrice(decimal.RequireFromString(value))
	require.NoError(t, err)
	return price
}

func testPosition(t *testing.T, symbol string, side tradingdomain.PositionSide, qty, mark string) tradingdomain.PositionSnapshot {
	t.Helper()
	instrument, err := tradingdomain.NewInstrumentID("unknown", symbol)
	require.NoError(t, err)
	return tradingdomain.PositionSnapshot{
		Instrument: instrument, Side: side, Quantity: testQuantity(t, qty), MarkPrice: testPrice(t, mark),
	}
}

func (s *executionStub) AccountSnapshot(context.Context) (tradingdomain.AccountSnapshot, error) {
	return s.account, s.accountErr
}

func (s *executionStub) Positions(context.Context) ([]tradingdomain.PositionSnapshot, error) {
	return s.positions, s.positionsErr
}

func (s *executionStub) MarketPrice(_ context.Context, _ tradingdomain.InstrumentID) (tradingdomain.Price, error) {
	if s.priceErr != nil {
		return tradingdomain.Price{}, s.priceErr
	}
	if s.price.IsPositive() {
		return s.price, nil
	}
	return tradingdomain.NewPrice(decimal.NewFromInt(90))
}

func (s *executionStub) SetLeverage(context.Context, tradingdomain.InstrumentID, int) error {
	return nil
}

func (s *executionStub) SetMarginMode(context.Context, tradingdomain.InstrumentID, tradingdomain.MarginMode) error {
	return nil
}

func (s *executionStub) FormatQuantity(_ context.Context, _ tradingdomain.InstrumentID, quantity tradingdomain.Quantity) (tradingdomain.FormattedQuantity, error) {
	return tradingdomain.FormattedQuantity{Text: quantity.String(), Value: quantity.Decimal()}, nil
}

func (s *executionStub) SubmitOrder(ctx context.Context, intent tradingdomain.OrderIntent) (tradingdomain.OrderReport, error) {
	if s.submitHook != nil {
		return s.submitHook(ctx, intent)
	}
	s.request = intent
	if intent.Effect == tradingdomain.EffectClose {
		qty := intent.Quantity.Decimal().InexactFloat64()
		s.closes = append(s.closes, qty)
		report := s.closeReport
		if report.Instrument.Venue == "" {
			report.Instrument = intent.Instrument
		}
		if report.RequestedQuantity.IsZero() {
			report.RequestedQuantity = intent.Quantity
		}
		if report.PositionSide == "" {
			report.PositionSide = intent.PositionSide
		}
		if report.Effect == "" {
			report.Effect = intent.Effect
		}
		return report, s.closeErr
	}
	report := s.placed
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
	if report.LimitPrice.Decimal().IsZero() && intent.Price.IsPositive() {
		report.LimitPrice = intent.Price
	}
	return report, s.placedErr
}

func (s *executionStub) Order(_ context.Context, instrument tradingdomain.InstrumentID, orderID string) (tradingdomain.OrderReport, error) {
	if s.orderErr != nil {
		return tradingdomain.OrderReport{}, s.orderErr
	}
	report, ok := s.statuses[orderID]
	if !ok {
		return tradingdomain.OrderReport{}, errors.New("order unavailable")
	}
	if report.Instrument.Venue == "" {
		report.Instrument = instrument
	}
	if report.VenueOrderID == "" {
		report.VenueOrderID = orderID
	}
	return report, nil
}

func (s *executionStub) OrderByClientIndex(_ context.Context, instrument tradingdomain.InstrumentID, index int64) (tradingdomain.OrderReport, error) {
	if s.lookupErr != nil {
		return tradingdomain.OrderReport{}, s.lookupErr
	}
	if s.lookup == nil || s.lookup.ClientOrderIndex != index {
		return tradingdomain.OrderReport{}, errors.New("not yet visible")
	}
	report := *s.lookup
	if report.Instrument.Venue == "" {
		report.Instrument = instrument
	}
	return report, nil
}

func (s *executionStub) OrderCapabilities(context.Context, tradingdomain.InstrumentID) (tradingdomain.OrderCapabilities, error) {
	return tradingdomain.OrderCapabilities{
		OrderTypes: []tradingdomain.OrderType{tradingdomain.OrderTypeMarket, tradingdomain.OrderTypeLimit},
		Effects:    []tradingdomain.OrderEffect{tradingdomain.EffectOpen, tradingdomain.EffectClose},
	}, nil
}

func (s *executionStub) ResolveOrder(ctx context.Context, instrument tradingdomain.InstrumentID, ref tradingdomain.OrderReference) (tradingdomain.OrderReport, error) {
	if err := ref.Validate(); err != nil {
		return tradingdomain.OrderReport{}, err
	}
	if ref.ClientOrderIndex > 0 {
		return s.OrderByClientIndex(ctx, instrument, ref.ClientOrderIndex)
	}
	return s.Order(ctx, instrument, ref.VenueOrderID)
}

func (s *executionStub) OpenOrders(context.Context, tradingdomain.InstrumentID) ([]tradingdomain.RestingOrder, error) {
	return nil, nil
}

func (s *executionStub) SubmitProtection(_ context.Context, intent tradingdomain.ProtectionIntent) (tradingdomain.OrderReport, error) {
	qty := intent.Quantity.Decimal().InexactFloat64()
	s.protections = append(s.protections, qty)
	var err error
	if intent.Kind == tradingdomain.ProtectionStopLoss {
		s.stopCalls++
		s.stopQtys = append(s.stopQtys, qty)
		err = s.stopErr
	} else {
		s.profitCalls++
		s.profitQtys = append(s.profitQtys, qty)
		err = s.profitErr
	}
	report := s.protectReport
	if report.Instrument.Venue == "" {
		report.Instrument = intent.Instrument
	}
	if report.ClientOrderID == "" {
		report.ClientOrderID = intent.ClientOrderID
	}
	if report.Effect == "" {
		report.Effect = tradingdomain.EffectProtect
	}
	if report.PositionSide == "" {
		report.PositionSide = intent.PositionSide
	}
	if report.RequestedQuantity.IsZero() {
		report.RequestedQuantity = intent.Quantity
	}
	if report.State == "" {
		report.State = tradingdomain.OrderSubmitted
	}
	if err != nil {
		var pending interface{ PendingClientIndex() int64 }
		if errors.As(err, &pending) {
			report.ClientOrderIndex = pending.PendingClientIndex()
			report.State = tradingdomain.OrderPendingConfirmation
		}
		return report, fmt.Errorf("submit protection %s for %s: %w", intent.Kind, intent.Instrument.Symbol, err)
	}
	return report, nil
}

func (s *executionStub) CancelProtection(ctx context.Context, request tradingdomain.ProtectionCancelRequest) error {
	return s.CancelOrders(ctx, request.CancelOrderRequest())
}

func (s *executionStub) ApplyContractSettings(ctx context.Context, instrument tradingdomain.InstrumentID, settings tradingdomain.ContractSettings) error {
	if err := settings.Validate(); err != nil {
		return err
	}
	if settings.MarginMode != "" {
		if err := s.SetMarginMode(ctx, instrument, settings.MarginMode); err != nil {
			return err
		}
	}
	if settings.Leverage > 0 {
		return s.SetLeverage(ctx, instrument, settings.Leverage)
	}
	return nil
}

func (s *executionStub) ReviewOpenMargin(_ context.Context, _ tradingdomain.InstrumentID, _ tradingdomain.MarginMode) (tradingdomain.OpenMarginBasis, error) {
	return tradingdomain.NewOpenMarginBasis(s.account)
}

func (s *executionStub) CancelOrders(_ context.Context, request tradingdomain.CancelOrderRequest) error {
	if s.cancelErr != nil {
		return s.cancelErr
	}
	if request.Scope == tradingdomain.CancelSingle {
		s.cancel = request.OrderID
	}
	return nil
}

func (s *executionStub) OrderBook(context.Context, tradingdomain.InstrumentID, int) (tradingdomain.OrderBook, error) {
	return tradingdomain.OrderBook{}, nil
}

func (s *executionStub) ClosedPnL(context.Context, tradingdomain.ClosedPnLQuery) ([]tradingdomain.ClosedPnL, error) {
	return nil, nil
}

func executionTrader(st tradingdomain.DerivativeVenue) *AutoTrader {
	cfg := &store.GridStrategyConfig{TotalInvestment: 100, GridCount: 1, Leverage: 1, Symbol: "BTC"}
	return &AutoTrader{
		execution: st, config: AutoTraderConfig{StrategyConfig: &store.StrategyConfig{GridConfig: cfg}},
		gridState:             &GridState{Levels: []kernel.GridLevelInfo{{Price: 100}}, OrderBook: map[string]int{}},
		positionFirstSeenTime: map[string]int64{},
	}
}

func TestGridPlacementUsesConfirmedStatusAndCappedSize(t *testing.T) {
	symbol := "BTC"
	instrument, _ := tradingdomain.NewInstrumentID("unknown", symbol)
	for _, tc := range []struct {
		status              tradingdomain.OrderState
		filled, submitted   float64
		state               griddomain.LevelState
		position, remaining float64
	}{
		{tradingdomain.OrderFilled, 0, 0, griddomain.LevelFilled, 1, 0},
		{tradingdomain.OrderCanceled, 0, 0, griddomain.LevelEmpty, 0, 0},
		{tradingdomain.OrderCanceled, 0.4, 1, griddomain.LevelFilled, 0.4, 0},
		{tradingdomain.OrderOpen, 0, 0, griddomain.LevelPending, 0, 1},
		{tradingdomain.OrderOpen, 0, 0.999, griddomain.LevelPending, 0, 0.999},
		{tradingdomain.OrderPartiallyFilled, 0.4, 1, griddomain.LevelPending, 0.4, 0.6},
	} {
		t.Run(string(tc.status)+"/"+fmt.Sprint(tc.filled)+"/"+fmt.Sprint(tc.submitted), func(t *testing.T) {
			placed := tradingdomain.OrderReport{
				VenueOrderID: "11", Instrument: instrument, State: tc.status,
				FilledQuantity: testQuantity(t, fmt.Sprint(tc.filled)), AverageFillPrice: testPrice(t, "99"),
			}
			if tc.submitted > 0 {
				placed.RequestedQuantity = testQuantity(t, fmt.Sprint(tc.submitted))
			}
			stub := &executionStub{placed: placed}
			at := executionTrader(stub)
			require.NoError(t, at.placeGridLimitOrder(&kernel.Decision{Symbol: symbol, Price: 100, Quantity: 2}, "BUY"))
			require.Equal(t, 1.0, stub.request.Quantity.Decimal().InexactFloat64())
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
	s := &executionStub{statuses: map[string]tradingdomain.OrderReport{
		"a": {VenueOrderID: "a", State: tradingdomain.OrderPartiallyFilled, FilledQuantity: testQuantity(t, "0.4"), AverageFillPrice: testPrice(t, "99"), RequestedQuantity: testQuantity(t, "1")},
		"b": {VenueOrderID: "b", State: tradingdomain.OrderCanceled},
	}}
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
	s.statuses["a"] = tradingdomain.OrderReport{VenueOrderID: "a", State: tradingdomain.OrderFilled, FilledQuantity: testQuantity(t, "1"), AverageFillPrice: testPrice(t, "98.5"), RequestedQuantity: testQuantity(t, "1")}
	at.syncGridState()
	require.Equal(t, griddomain.LevelFilled, g.Levels[0].State)
	require.Equal(t, 98.5, g.Levels[0].PositionEntry)
	require.Equal(t, 1, g.TotalTrades)
	require.Equal(t, map[string]int{"c": 2}, g.OrderBook)
}

func TestGridStopOnlyRetriesRemainingQuantity(t *testing.T) {
	s := &executionStub{
		closeReport: tradingdomain.OrderReport{State: tradingdomain.OrderPartiallyFilled, FilledQuantity: testQuantity(t, "0.4"), AverageFillPrice: testPrice(t, "95")},
		closeErr:    errors.New("partial IOC"),
	}
	at := executionTrader(s)
	at.config.StrategyConfig.GridConfig.StopLossPct = 5
	level := &at.gridState.Levels[0]
	*level = kernel.GridLevelInfo{State: "filled", Side: "buy", PositionEntry: 100, PositionSize: 1}
	at.checkAndExecuteStopLoss()
	require.Equal(t, 0.6, level.PositionSize)
	require.Equal(t, griddomain.LevelFilled, level.State)
	s.closeReport = tradingdomain.OrderReport{State: tradingdomain.OrderFilled, FilledQuantity: testQuantity(t, "0.6")}
	s.closeErr = errors.New("cleanup failed after fill")
	at.checkAndExecuteStopLoss()
	at.checkAndExecuteStopLoss()
	require.Equal(t, []float64{1, 0.6}, s.closes)
	require.Equal(t, griddomain.LevelStopped, level.State)
	require.Zero(t, level.PositionSize)
	require.Equal(t, -8.0, at.gridState.DailyPnL)
}

func TestGridStopWaitsForUnconfirmedClose(t *testing.T) {
	s := &executionStub{
		closeReport: tradingdomain.OrderReport{State: tradingdomain.OrderPendingConfirmation, ClientOrderIndex: 123},
		closeErr:    errors.New("timeout"),
	}
	at := executionTrader(s)
	at.config.StrategyConfig.GridConfig.StopLossPct = 5
	at.gridState.Levels[0] = kernel.GridLevelInfo{State: "filled", Side: "buy", PositionEntry: 100, PositionSize: 1}
	at.checkAndExecuteStopLoss()
	at.checkAndExecuteStopLoss()
	s.lookup = &tradingdomain.OrderReport{ClientOrderIndex: 123, State: tradingdomain.OrderCanceled, FilledQuantity: testQuantity(t, "0.4")}
	at.checkAndExecuteStopLoss()
	require.Equal(t, []float64{1}, s.closes)
	require.Equal(t, 0.6, at.gridState.Levels[0].PositionSize)
}

func TestGridStopIncludesFillDuringCancellation(t *testing.T) {
	s := &executionStub{
		lookup: &tradingdomain.OrderReport{
			VenueOrderID: "11", ClientOrderIndex: 77, State: tradingdomain.OrderCanceled, FilledQuantity: testQuantity(t, "0.7"),
		},
		closeReport: tradingdomain.OrderReport{State: tradingdomain.OrderFilled, FilledQuantity: testQuantity(t, "0.7")},
	}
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
		instrument, _ := tradingdomain.NewInstrumentID("unknown", "BTC")
		order := tradingdomain.OrderReport{
			State: tradingdomain.OrderPartiallyFilled, VenueOrderID: "101", Instrument: instrument,
			FilledQuantity: testQuantity(t, "0.4"), AverageFillPrice: testPrice(t, "102"), RequestedQuantity: testQuantity(t, "1"),
		}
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
