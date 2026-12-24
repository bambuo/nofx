package trader

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"strings"
	"time"

	tradingdomain "nofx/domain/trading"

	"github.com/shopspring/decimal"
)

// legacyVenue adapts the established map-based Trader interface to the typed
// execution port. Provider quirks remain here while the trading core starts
// consuming canonical snapshots and reports.
type legacyVenue struct {
	trader Trader
	venue  string
	now    func() time.Time
}

var _ tradingdomain.ExecutionVenue = (*legacyVenue)(nil)

func newLegacyVenue(trader Trader, exchange string) *legacyVenue {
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
	return newLegacyVenue(at.trader, at.exchange)
}

func (at *AutoTrader) executionVenueName() string {
	return normalizedVenueName(at.exchange)
}

func (v *legacyVenue) AccountSnapshot(ctx context.Context) (tradingdomain.AccountSnapshot, error) {
	if err := contextErr(ctx); err != nil {
		return tradingdomain.AccountSnapshot{}, err
	}
	raw, err := v.trader.GetBalance()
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
		Currency: currency, TotalEquity: equity, WalletBalance: wallet,
		AvailableBalance: available, UnrealizedPnL: unrealized, MarginUsed: margin,
		ObservedAt: v.now(),
	}, nil
}

func (v *legacyVenue) Positions(ctx context.Context) ([]tradingdomain.PositionSnapshot, error) {
	if err := contextErr(ctx); err != nil {
		return nil, err
	}
	var (
		raw []map[string]any
		err error
	)
	if reader, ok := v.trader.(interface {
		GetFreshPositions() ([]map[string]any, error)
	}); ok {
		raw, err = reader.GetFreshPositions()
	} else {
		raw, err = v.trader.GetPositions()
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
		positionSide, err := parsePositionSide(fmt.Sprint(item["side"]))
		if err != nil {
			return nil, fmt.Errorf("position %d %s: %w", i, symbol, err)
		}
		amount, ok := decimalField(item, "positionAmt")
		if !ok || !amount.IsPositive() {
			// Some adapters expose signed amounts. Direction still comes from side.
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
	if intent.Type != tradingdomain.OrderTypeMarket {
		return base, fmt.Errorf("legacy venue adapter supports market orders only, got %s", intent.Type)
	}
	quantity := intent.Quantity.Decimal().InexactFloat64()
	if intent.CloseAll {
		quantity = 0
	} else if math.IsNaN(quantity) || math.IsInf(quantity, 0) || quantity <= 0 {
		return base, fmt.Errorf("invalid order quantity: %s", intent.Quantity)
	}
	var (
		raw map[string]any
		err error
	)
	switch {
	case intent.Effect == tradingdomain.EffectOpen && intent.PositionSide == tradingdomain.PositionLong:
		raw, err = v.trader.OpenLong(intent.Instrument.Symbol, quantity, intent.Leverage)
	case intent.Effect == tradingdomain.EffectOpen && intent.PositionSide == tradingdomain.PositionShort:
		raw, err = v.trader.OpenShort(intent.Instrument.Symbol, quantity, intent.Leverage)
	case intent.Effect == tradingdomain.EffectClose && intent.PositionSide == tradingdomain.PositionLong:
		raw, err = v.trader.CloseLong(intent.Instrument.Symbol, quantity)
	case intent.Effect == tradingdomain.EffectClose && intent.PositionSide == tradingdomain.PositionShort:
		raw, err = v.trader.CloseShort(intent.Instrument.Symbol, quantity)
	default:
		return base, fmt.Errorf("unsupported order intent effect=%s side=%s", intent.Effect, intent.PositionSide)
	}
	report := orderReportFromMap(raw, base, v.now)
	if err != nil {
		return report, fmt.Errorf("submit %s %s %s: %w", intent.Effect, intent.PositionSide, intent.Instrument.Symbol, err)
	}
	return report, nil
}

func (v *legacyVenue) Order(ctx context.Context, instrument tradingdomain.InstrumentID, orderID string) (tradingdomain.OrderReport, error) {
	if err := contextErr(ctx); err != nil {
		return tradingdomain.OrderReport{}, err
	}
	raw, err := v.trader.GetOrderStatus(instrument.Symbol, orderID)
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

func orderReportFromMap(raw map[string]any, base tradingdomain.OrderReport, now func() time.Time) tradingdomain.OrderReport {
	report := base
	if raw == nil {
		return report
	}
	if status, ok := raw["status"]; ok && status != nil {
		report.State = tradingdomain.ParseOrderState(fmt.Sprint(status))
	}
	if id := pendingOrderID(raw["orderId"]); id != "" {
		report.VenueOrderID = id
	}
	if idx, ok := int64Value(raw["client_order_index"]); ok && idx > 0 {
		report.ClientOrderIndex = idx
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
