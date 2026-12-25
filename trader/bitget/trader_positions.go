package bitget

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"time"

	tradingdomain "nofx/domain/trading"

	"github.com/shopspring/decimal"
)

// Positions 获取全部仓位。
func (t *BitgetTrader) Positions(ctx context.Context) ([]tradingdomain.PositionSnapshot, error) {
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
func (t *BitgetTrader) freshPositions(ctx context.Context) ([]tradingdomain.PositionSnapshot, error) {
	params := url.Values{"productType": {"USDT-FUTURES"}, "marginCoin": {"USDT"}}
	data, err := t.doRequestContext(ctx, "GET", bitgetPositionPath, params)
	if err != nil {
		return nil, fmt.Errorf("failed to get positions: %w", err)
	}
	var positions []struct {
		Symbol           string `json:"symbol"`
		HoldSide         string `json:"holdSide"`
		OpenPriceAvg     string `json:"openPriceAvg"`
		MarkPrice        string `json:"markPrice"`
		Total            string `json:"total"`
		Available        string `json:"available"`
		UnrealizedPL     string `json:"unrealizedPL"`
		Leverage         string `json:"leverage"`
		LiquidationPrice string `json:"liquidationPrice"`
		MarginSize       string `json:"marginSize"`
		CTime            string `json:"cTime"`
		UTime            string `json:"uTime"`
	}
	if err := json.Unmarshal(data, &positions); err != nil {
		return nil, fmt.Errorf("failed to parse position data: %w", err)
	}
	result := make([]tradingdomain.PositionSnapshot, 0, len(positions))
	observedAt := time.Now().UTC()
	for _, pos := range positions {
		total, err := bitgetDecimal(pos.Total)
		if err != nil {
			return nil, fmt.Errorf("position %s total: %w", pos.Symbol, err)
		}
		if !total.IsPositive() {
			continue
		}
		entryPrice, err := bitgetDecimal(pos.OpenPriceAvg)
		if err != nil {
			return nil, err
		}
		markPrice, err := bitgetDecimal(pos.MarkPrice)
		if err != nil {
			return nil, err
		}
		unrealizedPnL, err := bitgetDecimal(pos.UnrealizedPL)
		if err != nil {
			return nil, err
		}
		leverageDecimal, err := bitgetDecimal(pos.Leverage)
		if err != nil {
			return nil, err
		}
		liqPrice, err := bitgetDecimal(pos.LiquidationPrice)
		if err != nil {
			return nil, err
		}
		marginSize, err := bitgetDecimal(pos.MarginSize)
		if err != nil {
			return nil, err
		}
		cTime, _ := bitgetDecimal(pos.CTime)

		side, err := tradingdomain.ParsePositionSide(pos.HoldSide)
		if err != nil {
			return nil, fmt.Errorf("position %s: %w", pos.Symbol, err)
		}
		instrument, err := tradingdomain.NewInstrumentID("bitget", pos.Symbol)
		if err != nil {
			return nil, err
		}
		quantity, err := tradingdomain.NewQuantity(total)
		if err != nil {
			return nil, err
		}
		entry, err := tradingdomain.NewPrice(entryPrice)
		if err != nil {
			return nil, err
		}
		mark, err := tradingdomain.NewPrice(markPrice)
		if err != nil {
			return nil, err
		}
		liquidation, err := tradingdomain.NewPrice(liqPrice)
		if err != nil {
			return nil, err
		}
		leverage := int(leverageDecimal.IntPart())
		if !marginSize.IsPositive() && markPrice.IsPositive() && leverage > 0 {
			marginSize = total.Mul(markPrice).Div(decimal.NewFromInt(int64(leverage)))
		}
		var openedAt time.Time
		if !cTime.IsZero() {
			openedAt = time.UnixMilli(cTime.IntPart()).UTC()
		}
		result = append(result, tradingdomain.PositionSnapshot{
			Instrument:       instrument,
			Side:             side,
			Quantity:         quantity,
			EntryPrice:       entry,
			MarkPrice:        mark,
			Leverage:         leverage,
			UnrealizedPnL:    tradingdomain.NewMoney(unrealizedPnL, "USDT"),
			LiquidationPrice: liquidation,
			MarginUsed:       tradingdomain.NewMoney(marginSize, "USDT"),
			OpenedAt:         openedAt,
			ObservedAt:       observedAt,
		})
	}
	t.positionsCacheMutex.Lock()
	t.cachedPositions = append([]tradingdomain.PositionSnapshot(nil), result...)
	t.positionsCacheTime = time.Now()
	t.positionsCacheMutex.Unlock()
	return result, nil
}

// ClosedPnL 获取已平仓仓位 PnL 记录。
func (t *BitgetTrader) ClosedPnL(ctx context.Context, query tradingdomain.ClosedPnLQuery) ([]tradingdomain.ClosedPnL, error) {
	limit := query.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 100 {
		limit = 100
	}
	params := url.Values{
		"productType": {"USDT-FUTURES"},
		"startTime":   {fmt.Sprintf("%d", query.Since.UnixMilli())},
		"limit":       {fmt.Sprintf("%d", limit)},
	}
	data, err := t.doRequestContext(ctx, "GET", "/api/v2/mix/position/history-position", params)
	if err != nil {
		return nil, fmt.Errorf("failed to get positions history: %w", err)
	}
	var resp struct {
		List []struct {
			Symbol          string `json:"symbol"`
			HoldSide        string `json:"holdSide"`
			OpenPriceAvg    string `json:"openPriceAvg"`
			ClosePriceAvg   string `json:"closePriceAvg"`
			CloseVol        string `json:"closeVol"`
			AchievedProfits string `json:"achievedProfits"`
			TotalFee        string `json:"totalFee"`
			Leverage        string `json:"leverage"`
			CTime           string `json:"cTime"`
			UTime           string `json:"uTime"`
		} `json:"list"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("failed to parse response: %w", err)
	}
	records := make([]tradingdomain.ClosedPnL, 0, len(resp.List))
	for _, pos := range resp.List {
		instrument, err := tradingdomain.NewInstrumentID("bitget", pos.Symbol)
		if err != nil {
			return nil, err
		}
		side, err := tradingdomain.ParsePositionSide(pos.HoldSide)
		if err != nil {
			return nil, err
		}
		entry, err := bitgetDecimal(pos.OpenPriceAvg)
		if err != nil {
			return nil, err
		}
		exitPrice, err := bitgetDecimal(pos.ClosePriceAvg)
		if err != nil {
			return nil, err
		}
		quantity, err := bitgetDecimal(pos.CloseVol)
		if err != nil {
			return nil, err
		}
		profits, err := bitgetDecimal(pos.AchievedProfits)
		if err != nil {
			return nil, err
		}
		fee, err := bitgetDecimal(pos.TotalFee)
		if err != nil {
			return nil, err
		}
		leverage, err := bitgetDecimal(pos.Leverage)
		if err != nil {
			return nil, err
		}
		cTime, err := bitgetDecimal(pos.CTime)
		if err != nil {
			return nil, err
		}
		uTime, err := bitgetDecimal(pos.UTime)
		if err != nil {
			return nil, err
		}
		entryPriceValue, err := tradingdomain.NewPrice(entry)
		if err != nil {
			return nil, err
		}
		exitPriceValue, err := tradingdomain.NewPrice(exitPrice)
		if err != nil {
			return nil, err
		}
		quantityValue, err := tradingdomain.NewQuantity(quantity)
		if err != nil {
			return nil, err
		}
		records = append(records, tradingdomain.ClosedPnL{
			Instrument:   instrument,
			PositionSide: side,
			EntryPrice:   entryPriceValue,
			ExitPrice:    exitPriceValue,
			Quantity:     quantityValue,
			RealizedPnL:  tradingdomain.NewMoney(profits, "USDT"),
			Commission:   tradingdomain.NewMoney(fee.Neg(), "USDT"),
			Leverage:     int(leverage.IntPart()),
			OpenedAt:     time.UnixMilli(cTime.IntPart()).UTC(),
			ClosedAt:     time.UnixMilli(uTime.IntPart()).UTC(),
			CloseType:    "unknown",
		})
	}
	return records, nil
}
