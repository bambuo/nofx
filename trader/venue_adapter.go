package trader

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strings"
	"time"

	tradingdomain "nofx/domain/trading"

	"github.com/shopspring/decimal"
)

// legacyVenue 将现有基于 map 的 Trader 接口适配为类型化
// 执行端口。交易所差异保留在此处，交易核心开始
// 消费规范快照和回执。
type legacyVenue struct {
	trader LegacyTrader
	venue  string
	now    func() time.Time
}

var _ tradingdomain.ExecutionVenue = (*legacyVenue)(nil)

func newLegacyVenue(trader LegacyTrader, exchange string) *legacyVenue {
	return &legacyVenue{trader: trader, venue: normalizedVenueName(exchange), now: func() time.Time { return time.Now().UTC() }}
}

func normalizedVenueName(exchange string) string {
	venue := strings.ToLower(strings.TrimSpace(exchange))
	if venue == "" {
		return "unknown"
	}
	return venue
}

func (at *AutoTrader) executionVenue() tradingdomain.ExecutionVenue {
	if at.execution != nil {
		return at.execution
	}
	panic("trader execution venue is not configured")
}

func (at *AutoTrader) executionVenueName() string {
	return normalizedVenueName(at.exchange)
}

func (v *legacyVenue) AccountSnapshot(ctx context.Context) (tradingdomain.AccountSnapshot, error) {
	if err := contextErr(ctx); err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	raw, err := invokeLegacy(ctx, v.trader.GetBalance)
	if ctxErr := contextErr(ctx); ctxErr != nil {
		return tradingdomain.AccountSnapshot{}, ctxErr
	}
	if err != nil {
		return tradingdomain.AccountSnapshot{}, fmt.Errorf("get balance: %w", err)
	}
	currency := tradingdomain.CurrencyUnknown
	if c, ok := raw["currency"].(string); ok {
		currency = tradingdomain.ParseCurrency(c)
	} else if c, ok := raw["asset"].(string); ok {
		currency = tradingdomain.ParseCurrency(c)
	}
	wallet, _ := decimalField(raw, "totalWalletBalance")
	unrealized, _ := decimalField(raw, "totalUnrealizedProfit")
	available, _ := decimalField(raw, "availableBalance")
	equity, equityOK := decimalField(raw, "totalEquity")
	if !equityOK || !equity.IsPositive() {
		equity = wallet.Add(unrealized)
	}
	margin, _ := decimalField(raw, "totalMarginUsed")
	return tradingdomain.AccountSnapshot{
		Currency:         currency,
		TotalEquity:      tradingdomain.NewMoney(equity, currency),
		WalletBalance:    tradingdomain.NewMoney(wallet, currency),
		AvailableBalance: tradingdomain.NewMoney(available, currency),
		UnrealizedPnL:    tradingdomain.NewMoney(unrealized, currency),
		MarginUsed:       tradingdomain.NewMoney(margin, currency),
		ObservedAt:       v.now(),
	}, nil
}

func (v *legacyVenue) Positions(ctx context.Context) ([]tradingdomain.PositionSnapshot, error) {
	if err := contextErr(ctx); err != nil {
		return nil, err
	}
	raw, err := invokeLegacy(ctx, func() ([]map[string]any, error) {
		if reader, ok := v.trader.(interface {
			GetFreshPositions() ([]map[string]any, error)
		}); ok {
			return reader.GetFreshPositions()
		}
		return v.trader.GetPositions()
	})
	if ctxErr := contextErr(ctx); ctxErr != nil {
		return nil, ctxErr
	}
	if err != nil {
		return nil, fmt.Errorf("get positions: %w", err)
	}
	positions := make([]tradingdomain.PositionSnapshot, 0, len(raw))
	observedAt := v.now()
	for i, item := range raw {
		symbol, _ := item["symbol"].(string)
		instrument, err := tradingdomain.NewInstrumentID(v.venue, symbol)
		if err != nil {
			return nil, fmt.Errorf("position %d: %w", i, err)
		}
		amount, ok := decimalField(item, "positionAmt")
		rawSide := ""
		if sideValue, exists := item["side"]; exists && sideValue != nil {
			rawSide = strings.TrimSpace(fmt.Sprint(sideValue))
		}
		if strings.EqualFold(rawSide, "both") || rawSide == "" {
			if amount.IsNegative() {
				rawSide = "short"
			} else {
				rawSide = "long"
			}
		}
		positionSide, err := parsePositionSide(rawSide)
		if err != nil {
			return nil, fmt.Errorf("position %d %s: %w", i, symbol, err)
		}
		if !ok || !amount.IsPositive() {
			// 部分适配器返回带符号数量，方向仍由 side 决定。
			if ok {
				amount = amount.Abs()
			}
			if !amount.IsPositive() {
				continue
			}
		}
		quantity, err := tradingdomain.NewQuantity(amount)
		if err != nil {
			return nil, fmt.Errorf("position %d %s amount: %w", i, symbol, err)
		}
		entry, _ := decimalField(item, "entryPrice")
		mark, _ := decimalField(item, "markPrice")
		if !mark.IsPositive() && entry.IsPositive() {
			mark = entry
		}
		entryPrice, _ := tradingdomain.NewPrice(entry)
		markPrice, _ := tradingdomain.NewPrice(mark)
		liquidation, _ := decimalField(item, "liquidationPrice")
		liquidationPrice, _ := tradingdomain.NewPrice(liquidation)
		leverage := intField(item, "leverage")
		unrealized, _ := decimalFieldAliases(item, "unRealizedProfit", "unrealizedProfit", "unrealized_pnl")
		margin, _ := decimalField(item, "marginUsed")
		if !margin.IsPositive() && mark.IsPositive() && leverage > 0 {
			margin = amount.Mul(mark).Div(decimal.NewFromInt(int64(leverage)))
		}
		currency := tradingdomain.CurrencyUnknown
		var openedAt time.Time
		if created, ok := int64Value(item["createdTime"]); ok && created > 0 {
			openedAt = time.UnixMilli(created).UTC()
		}
		positions = append(positions, tradingdomain.PositionSnapshot{
			Instrument: instrument, Side: positionSide, Quantity: quantity,
			EntryPrice: entryPrice, MarkPrice: markPrice, Leverage: leverage,
			UnrealizedPnL:    tradingdomain.NewMoney(unrealized, currency),
			LiquidationPrice: liquidationPrice,
			MarginUsed:       tradingdomain.NewMoney(margin, currency),
			OpenedAt:         openedAt,
			ObservedAt:       observedAt,
		})
	}
	return positions, nil
}

func (v *legacyVenue) SubmitOrder(ctx context.Context, intent tradingdomain.OrderIntent) (tradingdomain.OrderReport, error) {
	if err := contextErr(ctx); err != nil {
		return tradingdomain.OrderReport{}, err
	}
	base := tradingdomain.OrderReport{
		ClientOrderID: intent.ClientOrderID, Instrument: intent.Instrument,
		Effect: intent.Effect, PositionSide: intent.PositionSide, Side: intent.Side,
		State: tradingdomain.OrderUnknown, RequestedQuantity: intent.Quantity,
		ObservedAt: v.now(),
	}
	if intent.Type == tradingdomain.OrderTypeLimit {
		return v.submitLimitOrder(ctx, intent, base)
	}
	if intent.Type != tradingdomain.OrderTypeMarket {
		return base, fmt.Errorf("legacy venue adapter supports market and limit orders only, got %s", intent.Type)
	}
	quantity := intent.Quantity.Decimal().InexactFloat64()
	if intent.CloseAll {
		quantity = 0
	} else if math.IsNaN(quantity) || math.IsInf(quantity, 0) || quantity <= 0 {
		return base, fmt.Errorf("invalid order quantity: %s", intent.Quantity)
	}
	type rawSubmission struct {
		raw map[string]any
		err error
	}
	var submit func() (map[string]any, error)
	switch {
	case intent.Effect == tradingdomain.EffectOpen && intent.PositionSide == tradingdomain.PositionLong:
		submit = func() (map[string]any, error) {
			return v.trader.OpenLong(intent.Instrument.Symbol, quantity, intent.Leverage)
		}
	case intent.Effect == tradingdomain.EffectOpen && intent.PositionSide == tradingdomain.PositionShort:
		submit = func() (map[string]any, error) {
			return v.trader.OpenShort(intent.Instrument.Symbol, quantity, intent.Leverage)
		}
	case intent.Effect == tradingdomain.EffectClose && intent.PositionSide == tradingdomain.PositionLong:
		submit = func() (map[string]any, error) { return v.trader.CloseLong(intent.Instrument.Symbol, quantity) }
	case intent.Effect == tradingdomain.EffectClose && intent.PositionSide == tradingdomain.PositionShort:
		submit = func() (map[string]any, error) { return v.trader.CloseShort(intent.Instrument.Symbol, quantity) }
	default:
		return base, fmt.Errorf("unsupported order intent effect=%s side=%s", intent.Effect, intent.PositionSide)
	}
	result, err := invokeLegacy(ctx, func() (rawSubmission, error) {
		raw, callErr := submit()
		return rawSubmission{raw: raw, err: callErr}, callErr
	})
	if ctxErr := contextErr(ctx); ctxErr != nil {
		return base, ctxErr
	}
	report := orderReportFromMap(result.raw, base, v.now)
	if err != nil {
		return report, fmt.Errorf("submit %s %s %s: %w", intent.Effect, intent.PositionSide, intent.Instrument.Symbol, err)
	}
	return report, nil
}

func (v *legacyVenue) Order(ctx context.Context, instrument tradingdomain.InstrumentID, orderID string) (tradingdomain.OrderReport, error) {
	if err := contextErr(ctx); err != nil {
		return tradingdomain.OrderReport{}, err
	}
	raw, err := invokeLegacy(ctx, func() (map[string]any, error) {
		return v.trader.GetOrderStatus(instrument.Symbol, orderID)
	})
	if ctxErr := contextErr(ctx); ctxErr != nil {
		return tradingdomain.OrderReport{}, ctxErr
	}
	base := tradingdomain.OrderReport{
		VenueOrderID: orderID, Instrument: instrument, State: tradingdomain.OrderUnknown,
		ObservedAt: v.now(),
	}
	report := orderReportFromMap(raw, base, v.now)
	if report.VenueOrderID == "" {
		report.VenueOrderID = orderID
	}
	if err != nil {
		return report, fmt.Errorf("query order %s: %w", orderID, err)
	}
	return report, nil
}

func (v *legacyVenue) submitLimitOrder(ctx context.Context, intent tradingdomain.OrderIntent, base tradingdomain.OrderReport) (tradingdomain.OrderReport, error) {
	gridTrader, ok := v.trader.(GridTrader)
	if !ok {
		return base, fmt.Errorf("venue %s does not support limit orders", v.venue)
	}
	request := &LimitOrderRequest{
		Symbol:       intent.Instrument.Symbol,
		Side:         intent.Side.String(),
		PositionSide: strings.ToUpper(intent.PositionSide.String()),
		Price:        intent.Price.Decimal().InexactFloat64(),
		Quantity:     intent.Quantity.Decimal().InexactFloat64(),
		Leverage:     intent.Leverage,
		PostOnly:     intent.PostOnly,
		ReduceOnly:   intent.ReduceOnly,
		ClientID:     intent.ClientOrderID.String(),
	}
	result, err := invokeLegacy(ctx, func() (*LimitOrderResult, error) {
		return gridTrader.PlaceLimitOrder(request)
	})
	if result == nil {
		return base, err
	}
	report := v.orderReportFromLimitResult(intent.Instrument, result, base)
	if err != nil {
		return report, fmt.Errorf("submit %s %s %s: %w", intent.Effect, intent.PositionSide, intent.Instrument.Symbol, err)
	}
	return report, nil
}

func (v *legacyVenue) orderReportFromLimitResult(instrument tradingdomain.InstrumentID, result *LimitOrderResult, base tradingdomain.OrderReport) tradingdomain.OrderReport {
	report := base
	report.Instrument = instrument
	report.VenueOrderID = strings.TrimSpace(result.OrderID)
	if key, err := tradingdomain.NewIdempotencyKey(result.ClientID); err == nil {
		report.ClientOrderID = key
	}
	report.ClientOrderIndex = result.ClientOrderIndex
	report.State = tradingdomain.ParseOrderState(result.Status)
	if result.ExecutedQty > 0 {
		if qty, err := tradingdomain.NewQuantity(decimal.NewFromFloat(result.ExecutedQty)); err == nil {
			report.FilledQuantity = qty
		}
	}
	if result.AvgPrice > 0 {
		if price, err := tradingdomain.NewPrice(decimal.NewFromFloat(result.AvgPrice)); err == nil {
			report.AverageFillPrice = price
		}
	}
	if result.Price > 0 {
		if price, err := tradingdomain.NewPrice(decimal.NewFromFloat(result.Price)); err == nil {
			report.LimitPrice = price
		}
	}
	if result.Quantity > 0 {
		if qty, err := tradingdomain.NewQuantity(decimal.NewFromFloat(result.Quantity)); err == nil {
			report.RequestedQuantity = qty
		}
	}
	report.ObservedAt = v.now()
	if merged, err := tradingdomain.ApplyOrderReport(base, report); err == nil {
		return merged
	}
	return report
}

func (v *legacyVenue) MarketPrice(ctx context.Context, instrument tradingdomain.InstrumentID) (tradingdomain.Price, error) {
	price, err := invokeLegacy(ctx, func() (float64, error) {
		return v.trader.GetMarketPrice(instrument.Symbol)
	})
	if err != nil {
		return tradingdomain.Price{}, fmt.Errorf("get market price for %s: %w", instrument.Symbol, err)
	}
	value, ok := decimalFromAny(price)
	if !ok {
		return tradingdomain.Price{}, fmt.Errorf("invalid market price for %s", instrument.Symbol)
	}
	return tradingdomain.NewPrice(value)
}

func (v *legacyVenue) SetLeverage(ctx context.Context, instrument tradingdomain.InstrumentID, leverage int) error {
	if leverage <= 0 {
		return fmt.Errorf("leverage must be greater than zero: %d", leverage)
	}
	if err := invokeLegacyErr(ctx, func() error { return v.trader.SetLeverage(instrument.Symbol, leverage) }); err != nil {
		return fmt.Errorf("set leverage for %s: %w", instrument.Symbol, err)
	}
	return nil
}

func (v *legacyVenue) SetMarginMode(ctx context.Context, instrument tradingdomain.InstrumentID, mode tradingdomain.MarginMode) error {
	if mode != tradingdomain.MarginCross && mode != tradingdomain.MarginIsolated {
		return fmt.Errorf("invalid margin mode %q", mode)
	}
	if err := invokeLegacyErr(ctx, func() error { return v.trader.SetMarginMode(instrument.Symbol, mode.IsCross()) }); err != nil {
		return fmt.Errorf("set margin mode for %s: %w", instrument.Symbol, err)
	}
	return nil
}

func (v *legacyVenue) FormatQuantity(ctx context.Context, instrument tradingdomain.InstrumentID, quantity tradingdomain.Quantity) (tradingdomain.FormattedQuantity, error) {
	text, err := invokeLegacy(ctx, func() (string, error) {
		return v.trader.FormatQuantity(instrument.Symbol, quantity.Decimal().InexactFloat64())
	})
	if err != nil {
		return tradingdomain.FormattedQuantity{}, fmt.Errorf("format quantity for %s: %w", instrument.Symbol, err)
	}
	value, err := decimal.NewFromString(strings.TrimSpace(text))
	if err != nil {
		return tradingdomain.FormattedQuantity{}, fmt.Errorf("venue returned invalid formatted quantity %q: %w", text, err)
	}
	return tradingdomain.FormattedQuantity{Text: strings.TrimSpace(text), Value: value}, nil
}

func (v *legacyVenue) OrderByClientIndex(ctx context.Context, instrument tradingdomain.InstrumentID, index int64) (tradingdomain.OrderReport, error) {
	base := tradingdomain.OrderReport{
		ClientOrderIndex: index, Instrument: instrument, State: tradingdomain.OrderUnknown,
		ObservedAt: v.now(),
	}
	lookup, ok := v.trader.(interface {
		OrderByClientIndex(string, int64) (*LimitOrderResult, error)
	})
	if !ok {
		return base, fmt.Errorf("client order index lookup is not supported by %s", v.venue)
	}
	result, err := invokeLegacy(ctx, func() (*LimitOrderResult, error) {
		return lookup.OrderByClientIndex(instrument.Symbol, index)
	})
	if result == nil {
		if err == nil {
			err = fmt.Errorf("order not found")
		}
		return base, err
	}
	report := v.orderReportFromLimitResult(instrument, result, base)
	if err != nil {
		return report, fmt.Errorf("query order by client index %d: %w", index, err)
	}
	return report, nil
}

func (v *legacyVenue) OpenOrders(ctx context.Context, instrument tradingdomain.InstrumentID) ([]tradingdomain.RestingOrder, error) {
	raw, err := invokeLegacy(ctx, func() ([]OpenOrder, error) {
		return v.trader.GetOpenOrders(instrument.Symbol)
	})
	if err != nil {
		return nil, fmt.Errorf("get open orders for %s: %w", instrument.Symbol, err)
	}
	orders := make([]tradingdomain.RestingOrder, 0, len(raw))
	for _, item := range raw {
		order := tradingdomain.RestingOrder{
			OrderID:      item.OrderID,
			Instrument:   instrument,
			Side:         tradingdomain.OrderSide(strings.ToUpper(strings.TrimSpace(item.Side))),
			PositionSide: tradingdomain.PositionSide(strings.ToLower(strings.TrimSpace(item.PositionSide))),
			Type:         tradingdomain.OrderType(strings.ToUpper(strings.TrimSpace(item.Type))),
			State:        tradingdomain.ParseOrderState(item.Status),
		}
		if key, keyErr := tradingdomain.NewIdempotencyKey(item.OrderID); keyErr == nil {
			order.ClientOrderID = key
		}
		if price, ok := decimalFromAny(item.Price); ok {
			order.Price, _ = tradingdomain.NewPrice(price)
		}
		if trigger, ok := decimalFromAny(item.StopPrice); ok {
			order.TriggerPrice, _ = tradingdomain.NewPrice(trigger)
		}
		if qty, ok := decimalFromAny(item.Quantity); ok {
			order.Quantity, _ = tradingdomain.NewQuantity(qty)
		}
		orders = append(orders, order)
	}
	return orders, nil
}

func (v *legacyVenue) SubmitProtection(ctx context.Context, intent tradingdomain.ProtectionIntent) (tradingdomain.OrderReport, error) {
	base := tradingdomain.OrderReport{
		ClientOrderID: intent.ClientOrderID, Instrument: intent.Instrument,
		Effect: tradingdomain.EffectProtect, PositionSide: intent.PositionSide,
		State: tradingdomain.OrderSubmitted, RequestedQuantity: intent.Quantity,
		ObservedAt: v.now(),
	}
	var err error
	switch intent.Kind {
	case tradingdomain.ProtectionStopLoss:
		err = invokeLegacyErr(ctx, func() error {
			return v.trader.SetStopLoss(intent.Instrument.Symbol, strings.ToUpper(intent.PositionSide.String()), intent.Quantity.Decimal().InexactFloat64(), intent.TriggerPrice.Decimal().InexactFloat64())
		})
	case tradingdomain.ProtectionTakeProfit:
		err = invokeLegacyErr(ctx, func() error {
			return v.trader.SetTakeProfit(intent.Instrument.Symbol, strings.ToUpper(intent.PositionSide.String()), intent.Quantity.Decimal().InexactFloat64(), intent.TriggerPrice.Decimal().InexactFloat64())
		})
	default:
		return base, fmt.Errorf("unsupported protection kind %q", intent.Kind)
	}
	if err != nil {
		var pending interface{ PendingClientIndex() int64 }
		if errors.As(err, &pending) {
			base.ClientOrderIndex = pending.PendingClientIndex()
			base.State = tradingdomain.OrderPendingConfirmation
		} else if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			base.State = tradingdomain.OrderUnknown
		}
		return base, fmt.Errorf("submit protection %s for %s: %w", intent.Kind, intent.Instrument.Symbol, err)
	}
	return base, nil
}

func (v *legacyVenue) CancelOrders(ctx context.Context, request tradingdomain.CancelOrderRequest) error {
	symbol := request.Instrument.Symbol
	var err error
	switch request.Scope {
	case tradingdomain.CancelSingle:
		canceler, ok := v.trader.(interface {
			CancelOrder(string, string) error
		})
		if !ok {
			return fmt.Errorf("individual order cancellation is not supported by %s", v.venue)
		}
		err = invokeLegacyErr(ctx, func() error { return canceler.CancelOrder(symbol, request.OrderID) })
	case tradingdomain.CancelAll:
		err = invokeLegacyErr(ctx, func() error { return v.trader.CancelAllOrders(symbol) })
	case tradingdomain.CancelStopLoss:
		err = invokeLegacyErr(ctx, func() error { return v.trader.CancelStopLossOrders(symbol) })
	case tradingdomain.CancelTakeProfit:
		err = invokeLegacyErr(ctx, func() error { return v.trader.CancelTakeProfitOrders(symbol) })
	case tradingdomain.CancelAllProtection:
		err = invokeLegacyErr(ctx, func() error { return v.trader.CancelStopOrders(symbol) })
	default:
		return fmt.Errorf("invalid cancel scope %q", request.Scope)
	}
	if err != nil {
		return fmt.Errorf("cancel %s orders for %s: %w", request.Scope, symbol, err)
	}
	return nil
}

func (v *legacyVenue) OrderBook(ctx context.Context, instrument tradingdomain.InstrumentID, depth int) (tradingdomain.OrderBook, error) {
	gridTrader, ok := v.trader.(GridTrader)
	if !ok {
		return tradingdomain.OrderBook{}, fmt.Errorf("order book is not supported by %s", v.venue)
	}
	type rawBook struct {
		bids [][]float64
		asks [][]float64
	}
	raw, err := invokeLegacy(ctx, func() (rawBook, error) {
		bids, asks, err := gridTrader.GetOrderBook(instrument.Symbol, depth)
		return rawBook{bids: bids, asks: asks}, err
	})
	if err != nil {
		return tradingdomain.OrderBook{}, fmt.Errorf("get order book for %s: %w", instrument.Symbol, err)
	}
	book := tradingdomain.OrderBook{Instrument: instrument}
	var convertErr error
	convertLevels := func(rows [][]float64) []tradingdomain.PriceLevel {
		levels := make([]tradingdomain.PriceLevel, 0, len(rows))
		for i, row := range rows {
			if len(row) < 2 {
				convertErr = fmt.Errorf("order book level %d has %d fields", i, len(row))
				return nil
			}
			price, okPrice := decimalFromAny(row[0])
			qty, okQty := decimalFromAny(row[1])
			if !okPrice || !okQty {
				convertErr = fmt.Errorf("order book level %d contains invalid numbers", i)
				return nil
			}
			priceValue, errPrice := tradingdomain.NewPrice(price)
			qtyValue, errQty := tradingdomain.NewQuantity(qty)
			if errPrice != nil || errQty != nil {
				convertErr = errors.Join(errPrice, errQty)
				return nil
			}
			levels = append(levels, tradingdomain.PriceLevel{Price: priceValue, Quantity: qtyValue})
		}
		return levels
	}
	book.Bids = convertLevels(raw.bids)
	book.Asks = convertLevels(raw.asks)
	if convertErr != nil {
		return tradingdomain.OrderBook{}, convertErr
	}
	return book, nil
}

func (v *legacyVenue) ClosedPnL(ctx context.Context, query tradingdomain.ClosedPnLQuery) ([]tradingdomain.ClosedPnL, error) {
	raw, err := invokeLegacy(ctx, func() ([]ClosedPnLRecord, error) {
		return v.trader.GetClosedPnL(query.Since, query.Limit)
	})
	if err != nil {
		return nil, fmt.Errorf("get closed PnL: %w", err)
	}
	result := make([]tradingdomain.ClosedPnL, 0, len(raw))
	for i, item := range raw {
		instrument, err := tradingdomain.NewInstrumentID(v.venue, item.Symbol)
		if err != nil {
			return nil, fmt.Errorf("closed PnL %d: %w", i, err)
		}
		side, err := parsePositionSide(item.Side)
		if err != nil {
			return nil, fmt.Errorf("closed PnL %d: %w", i, err)
		}
		entry, _ := tradingdomain.NewPrice(decimal.NewFromFloat(item.EntryPrice))
		exit, _ := tradingdomain.NewPrice(decimal.NewFromFloat(item.ExitPrice))
		quantity, err := tradingdomain.NewQuantity(decimal.NewFromFloat(item.Quantity))
		if err != nil {
			return nil, fmt.Errorf("closed PnL %d quantity: %w", i, err)
		}
		result = append(result, tradingdomain.ClosedPnL{
			Instrument: instrument, PositionSide: side, EntryPrice: entry, ExitPrice: exit,
			Quantity: quantity, RealizedPnL: tradingdomain.NewMoney(decimal.NewFromFloat(item.RealizedPnL), tradingdomain.CurrencyUnknown),
			Commission: tradingdomain.NewMoney(decimal.NewFromFloat(item.Fee), tradingdomain.CurrencyUnknown),
			Leverage:   item.Leverage, OpenedAt: item.EntryTime, ClosedAt: item.ExitTime,
			OrderID: item.OrderID, CloseType: item.CloseType,
		})
	}
	return result, nil
}

func orderReportFromMap(raw map[string]any, base tradingdomain.OrderReport, now func() time.Time) tradingdomain.OrderReport {
	report := base
	if raw == nil {
		return report
	}
	if status, ok := raw["status"]; ok && status != nil {
		rawStatus := strings.TrimSpace(fmt.Sprint(status))
		report.State = tradingdomain.ParseOrderState(rawStatus)
		if report.State == tradingdomain.OrderUnknown && rawStatus != "" {
			report.Reason = rawStatus
		}
	}
	if id := pendingOrderID(raw["orderId"]); id != "" {
		report.VenueOrderID = id
	}
	if idx, ok := int64Value(raw["client_order_index"]); ok && idx > 0 {
		report.ClientOrderIndex = idx
	}
	if key := rawClientOrderID(raw); key != "" {
		report.ClientOrderID = key
	}
	if requested, ok := decimalField(raw, "quantity"); ok && requested.IsPositive() {
		if q, err := tradingdomain.NewQuantity(requested); err == nil {
			report.RequestedQuantity = q
		}
	}
	if filled, ok := decimalField(raw, "executedQty"); ok && filled.IsPositive() {
		if q, err := tradingdomain.NewQuantity(filled); err == nil {
			report.FilledQuantity = q
		}
	}
	if avg, ok := decimalField(raw, "avgPrice"); ok && avg.IsPositive() {
		if p, err := tradingdomain.NewPrice(avg); err == nil {
			report.AverageFillPrice = p
		}
	}
	if commission, ok := decimalField(raw, "commission"); ok {
		currency := tradingdomain.CurrencyUnknown
		if c, ok := raw["commissionAsset"].(string); ok {
			currency = tradingdomain.ParseCurrency(c)
		}
		report.Commission = tradingdomain.NewMoney(commission, currency)
	}
	if reason, ok := raw["reason"].(string); ok {
		report.Reason = reason
	}
	report.ObservedAt = now().UTC()
	if merged, err := tradingdomain.ApplyOrderReport(base, report); err == nil {
		return merged
	}
	return report
}

func decimalField(values map[string]any, key string) (decimal.Decimal, bool) {
	v, ok := values[key]
	if !ok || v == nil {
		return decimal.Zero, false
	}
	return decimalFromAny(v)
}

func decimalFieldAliases(values map[string]any, keys ...string) (decimal.Decimal, bool) {
	for _, key := range keys {
		if value, ok := decimalField(values, key); ok {
			return value, true
		}
	}
	return decimal.Zero, false
}

func decimalFromAny(value any) (decimal.Decimal, bool) {
	switch v := value.(type) {
	case decimal.Decimal:
		return v, true
	case string:
		d, err := decimal.NewFromString(strings.TrimSpace(v))
		return d, err == nil
	case json.Number:
		d, err := decimal.NewFromString(v.String())
		return d, err == nil
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return decimal.Zero, false
		}
		return decimal.NewFromFloat(v), true
	case float32:
		f := float64(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return decimal.Zero, false
		}
		return decimal.NewFromFloat(f), true
	case int:
		return decimal.NewFromInt(int64(v)), true
	case int64:
		return decimal.NewFromInt(v), true
	case int32:
		return decimal.NewFromInt(int64(v)), true
	case uint:
		return decimal.NewFromBigInt(newBigInt(uint64(v)), 0), true
	default:
		return decimal.Zero, false
	}
}

func newBigInt(v uint64) *big.Int {
	return new(big.Int).SetUint64(v)
}

func intField(values map[string]any, key string) int {
	d, ok := decimalField(values, key)
	if !ok {
		return 0
	}
	return int(d.IntPart())
}

func int64Value(value any) (int64, bool) {
	d, ok := decimalFromAny(value)
	if !ok {
		return 0, false
	}
	return d.IntPart(), true
}

func rawClientOrderID(raw map[string]any) tradingdomain.IdempotencyKey {
	for _, key := range []string{"clientOrderId", "client_order_id", "clientId", "clientID", "cloid"} {
		value, ok := raw[key]
		if !ok || value == nil {
			continue
		}
		if parsed, err := tradingdomain.NewIdempotencyKey(fmt.Sprint(value)); err == nil {
			return parsed
		}
	}
	return ""
}

func parsePositionSide(value string) (tradingdomain.PositionSide, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "long", "buy", "open_long":
		return tradingdomain.PositionLong, nil
	case "short", "sell", "open_short":
		return tradingdomain.PositionShort, nil
	default:
		return "", fmt.Errorf("unknown position side %q", value)
	}
}

func contextErr(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
		return nil
	}
}

type legacyCallResult[T any] struct {
	value T
	err   error
}

// invokeLegacy 保持对旧同步交易所实现的兼容，同时让类型化边界遵守调用方 context。
// 缓冲通道确保底层调用自行完成时不会因取消而永久阻塞；实盘订单取消后仍按 UNKNOWN
// 或待确认处理，并由幂等键阻止重复提交。
func invokeLegacy[T any](ctx context.Context, call func() (T, error)) (T, error) {
	if err := contextErr(ctx); err != nil {
		var zero T
		return zero, err
	}
	if ctx == nil || ctx.Done() == nil {
		return call()
	}
	result := make(chan legacyCallResult[T], 1)
	go func() {
		value, err := call()
		result <- legacyCallResult[T]{value: value, err: err}
	}()
	select {
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	case completed := <-result:
		return completed.value, completed.err
	}
}

func invokeLegacyErr(ctx context.Context, call func() error) error {
	_, err := invokeLegacy(ctx, func() (struct{}, error) {
		return struct{}{}, call()
	})
	return err
}
