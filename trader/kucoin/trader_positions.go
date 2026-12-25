package kucoin

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	tradingdomain "nofx/domain/trading"

	"github.com/shopspring/decimal"
)

func kucoinPositionKey(instrument tradingdomain.InstrumentID, side tradingdomain.PositionSide) string {
	return instrument.Key() + ":" + side.String()
}

// Positions 获取全部仓位。
func (t *KuCoinTrader) Positions(ctx context.Context) ([]tradingdomain.PositionSnapshot, error) {
	t.positionsCacheMutex.RLock()
	if t.cachedPositions != nil && time.Since(t.positionsCacheTime) < t.cacheDuration {
		cached := append([]tradingdomain.PositionSnapshot(nil), t.cachedPositions...)
		t.positionsCacheMutex.RUnlock()
		return cached, nil
	}
	t.positionsCacheMutex.RUnlock()
	return t.freshPositions(ctx)
}

// freshPositions 绕过缓存，用于订单风险检查。
func (t *KuCoinTrader) freshPositions(ctx context.Context) ([]tradingdomain.PositionSnapshot, error) {
	data, err := t.doRequestContext(ctx, "GET", kucoinPositionPath, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get positions: %w", err)
	}
	var positions []struct {
		Symbol           string      `json:"symbol"`
		CurrentQty       int64       `json:"currentQty"`
		AvgEntryPrice    json.Number `json:"avgEntryPrice"`
		MarkPrice        json.Number `json:"markPrice"`
		UnrealisedPnl    json.Number `json:"unrealisedPnl"`
		Leverage         json.Number `json:"leverage"`
		RealLeverage     json.Number `json:"realLeverage"`
		LiquidationPrice json.Number `json:"liquidationPrice"`
		Multiplier       json.Number `json:"multiplier"`
		IsOpen           bool        `json:"isOpen"`
		CrossMode        bool        `json:"crossMode"`
		OpeningTimestamp int64       `json:"openingTimestamp"`
		SettleCurrency   string      `json:"settleCurrency"`
	}
	if err := json.Unmarshal(data, &positions); err != nil {
		return nil, fmt.Errorf("failed to parse position data: %w", err)
	}
	result := make([]tradingdomain.PositionSnapshot, 0, len(positions))
	marginModes := make(map[string]tradingdomain.MarginMode, len(positions))
	observedAt := time.Now().UTC()
	for _, pos := range positions {
		if !pos.IsOpen || pos.CurrentQty == 0 {
			continue
		}
		symbol := t.convertSymbolBack(pos.Symbol)
		instrument, err := tradingdomain.NewInstrumentID("kucoin", symbol)
		if err != nil {
			return nil, err
		}
		side := tradingdomain.PositionLong
		qty := pos.CurrentQty
		if qty < 0 {
			side = tradingdomain.PositionShort
			qty = -qty
		}
		multiplier, err := kucoinNumber(pos.Multiplier)
		if err != nil {
			return nil, err
		}
		if !multiplier.IsPositive() {
			multiplier = decimal.RequireFromString("0.001")
		}
		quantityValue, err := tradingdomain.NewQuantity(decimal.NewFromInt(qty).Mul(multiplier))
		if err != nil {
			return nil, err
		}
		entryRaw, err := kucoinNumber(pos.AvgEntryPrice)
		if err != nil {
			return nil, err
		}
		markRaw, err := kucoinNumber(pos.MarkPrice)
		if err != nil {
			return nil, err
		}
		entryPrice, _ := tradingdomain.NewPrice(entryRaw)
		markPrice, _ := tradingdomain.NewPrice(markRaw)
		upl, err := kucoinNumber(pos.UnrealisedPnl)
		if err != nil {
			return nil, err
		}
		leverageRaw, err := kucoinNumber(pos.Leverage)
		if err != nil {
			return nil, err
		}
		if !leverageRaw.IsPositive() {
			leverageRaw, _ = kucoinNumber(pos.RealLeverage)
		}
		if !leverageRaw.IsPositive() {
			leverageRaw = decimal.NewFromInt(10)
		}
		liqRaw, err := kucoinNumber(pos.LiquidationPrice)
		if err != nil {
			return nil, err
		}
		liqPrice, _ := tradingdomain.NewPrice(liqRaw)
		leverage := int(leverageRaw.IntPart())
		marginUsed := decimal.Zero
		if markRaw.IsPositive() && leverage > 0 {
			marginUsed = quantityValue.Decimal().Mul(markRaw).Div(decimal.NewFromInt(int64(leverage)))
		}
		mode := tradingdomain.MarginIsolated
		if pos.CrossMode {
			mode = tradingdomain.MarginCross
		}
		marginModes[kucoinPositionKey(instrument, side)] = mode
		currency := tradingdomain.ParseCurrency(pos.SettleCurrency)
		if currency == tradingdomain.CurrencyUnknown {
			currency = "USDT"
		}
		var openedAt time.Time
		if pos.OpeningTimestamp > 0 {
			openedAt = time.UnixMilli(pos.OpeningTimestamp).UTC()
		}
		result = append(result, tradingdomain.PositionSnapshot{
			Instrument:       instrument,
			Side:             side,
			Quantity:         quantityValue,
			EntryPrice:       entryPrice,
			MarkPrice:        markPrice,
			Leverage:         leverage,
			UnrealizedPnL:    tradingdomain.NewMoney(upl, currency),
			LiquidationPrice: liqPrice,
			MarginUsed:       tradingdomain.NewMoney(marginUsed, currency),
			OpenedAt:         openedAt,
			ObservedAt:       observedAt,
		})
	}
	t.positionsCacheMutex.Lock()
	t.cachedPositions = append([]tradingdomain.PositionSnapshot(nil), result...)
	t.positionMarginModes = marginModes
	t.positionsCacheTime = time.Now()
	t.positionsCacheMutex.Unlock()
	return result, nil
}

func (t *KuCoinTrader) positionMarginMode(instrument tradingdomain.InstrumentID, side tradingdomain.PositionSide) tradingdomain.MarginMode {
	t.positionsCacheMutex.RLock()
	mode, ok := t.positionMarginModes[kucoinPositionKey(instrument, side)]
	t.positionsCacheMutex.RUnlock()
	if ok {
		return mode
	}
	return tradingdomain.MarginCross
}

// InvalidatePositionCache 清除仓位缓存。
func (t *KuCoinTrader) InvalidatePositionCache() {
	t.positionsCacheMutex.Lock()
	t.cachedPositions = nil
	t.positionMarginModes = nil
	t.positionsCacheTime = time.Time{}
	t.positionsCacheMutex.Unlock()
}
