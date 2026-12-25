package bybit

import (
	"context"
	"fmt"
	"strings"
	"time"

	tradingdomain "nofx/domain/trading"
	"nofx/logger"

	"github.com/shopspring/decimal"
)

// Positions 获取所有仓位。
func (t *BybitTrader) Positions(ctx context.Context) ([]tradingdomain.PositionSnapshot, error) {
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
func (t *BybitTrader) freshPositions(ctx context.Context) ([]tradingdomain.PositionSnapshot, error) {
	params := bybitParams(bybitPositionParams{Category: "linear", SettleCoin: "USDT"})
	result, err := t.client.NewUtaBybitServiceWithParams(params).GetPositionList(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get Bybit positions: %w", err)
	}
	if result.RetCode != 0 {
		return nil, fmt.Errorf("Bybit API error: %s", result.RetMsg)
	}
	var data struct {
		List []struct {
			Symbol        string `json:"symbol"`
			Side          string `json:"side"`
			Size          string `json:"size"`
			AvgPrice      string `json:"avgPrice"`
			MarkPrice     string `json:"markPrice"`
			UnrealisedPnL string `json:"unrealisedPnl"`
			Leverage      string `json:"leverage"`
			LiqPrice      string `json:"liqPrice"`
			CreatedTime   string `json:"createdTime"`
			UpdatedTime   string `json:"updatedTime"`
		} `json:"list"`
	}
	if err := decodeBybitResult(result.Result, &data); err != nil {
		return nil, fmt.Errorf("Bybit positions return format error: %w", err)
	}
	positions := make([]tradingdomain.PositionSnapshot, 0, len(data.List))
	observedAt := time.Now().UTC()
	for _, pos := range data.List {
		size, err := bybitDecimal(pos.Size)
		if err != nil {
			return nil, err
		}
		if size.IsZero() {
			continue
		}
		entryRaw, err := bybitDecimal(pos.AvgPrice)
		if err != nil {
			return nil, err
		}
		markRaw, err := bybitDecimal(pos.MarkPrice)
		if err != nil {
			return nil, err
		}
		upl, err := bybitDecimal(pos.UnrealisedPnL)
		if err != nil {
			return nil, err
		}
		leverageRaw, err := bybitDecimal(pos.Leverage)
		if err != nil {
			return nil, err
		}
		liqRaw, err := bybitDecimal(pos.LiqPrice)
		if err != nil {
			return nil, err
		}
		createdRaw, err := bybitDecimal(pos.CreatedTime)
		if err != nil {
			return nil, err
		}
		instrument, err := tradingdomain.NewInstrumentID("bybit", pos.Symbol)
		if err != nil {
			return nil, err
		}
		side := tradingdomain.PositionLong
		if strings.EqualFold(pos.Side, "Sell") {
			side = tradingdomain.PositionShort
		}
		quantity, err := tradingdomain.NewQuantity(size.Abs())
		if err != nil {
			return nil, err
		}
		entryPrice, _ := tradingdomain.NewPrice(entryRaw)
		markPrice, _ := tradingdomain.NewPrice(markRaw)
		liquidation, _ := tradingdomain.NewPrice(liqRaw)
		leverage := int(leverageRaw.IntPart())
		marginUsed := decimal.Zero
		if markRaw.IsPositive() && leverage > 0 {
			marginUsed = size.Abs().Mul(markRaw).Div(decimal.NewFromInt(int64(leverage)))
		}
		var openedAt time.Time
		if !createdRaw.IsZero() {
			openedAt = time.UnixMilli(createdRaw.IntPart()).UTC()
		}
		logger.Infof("[Bybit] 仓位：symbol=%s，side=%s，size=%s", pos.Symbol, side, size.Abs())
		positions = append(positions, tradingdomain.PositionSnapshot{
			Instrument:       instrument,
			Side:             side,
			Quantity:         quantity,
			EntryPrice:       entryPrice,
			MarkPrice:        markPrice,
			Leverage:         leverage,
			UnrealizedPnL:    tradingdomain.NewMoney(upl, "USDT"),
			LiquidationPrice: liquidation,
			MarginUsed:       tradingdomain.NewMoney(marginUsed, "USDT"),
			OpenedAt:         openedAt,
			ObservedAt:       observedAt,
		})
	}
	t.positionsCacheMutex.Lock()
	t.cachedPositions = append([]tradingdomain.PositionSnapshot(nil), positions...)
	t.positionsCacheTime = time.Now()
	t.positionsCacheMutex.Unlock()
	return positions, nil
}
