package kucoin

import (
	"encoding/json"
	"fmt"
	"time"
)

// GetPositions 获取全部仓位
func (t *KuCoinTrader) GetPositions() ([]map[string]any, error) {
	// 检查缓存
	t.positionsCacheMutex.RLock()
	if t.cachedPositions != nil && time.Since(t.positionsCacheTime) < t.cacheDuration {
		cached := t.cachedPositions
		t.positionsCacheMutex.RUnlock()
		return cached, nil
	}
	t.positionsCacheMutex.RUnlock()
	return t.GetFreshPositions()
}

// GetFreshPositions 绕过缓存，用于订单风险检查。
func (t *KuCoinTrader) GetFreshPositions() ([]map[string]any, error) {
	data, err := t.doRequest("GET", kucoinPositionPath, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get positions: %w", err)
	}

	var positions []struct {
		Symbol           string  `json:"symbol"`
		CurrentQty       int64   `json:"currentQty"`       // 仓位数量（整数张数）
		AvgEntryPrice    float64 `json:"avgEntryPrice"`    // 平均入场价
		MarkPrice        float64 `json:"markPrice"`        // 标记价格
		UnrealisedPnl    float64 `json:"unrealisedPnl"`    // 未实现 PnL
		Leverage         float64 `json:"leverage"`         // 杠杆设置
		RealLeverage     float64 `json:"realLeverage"`     // 有效杠杆（全仓模式下可能为 nil）
		LiquidationPrice float64 `json:"liquidationPrice"` // 强平价格
		Multiplier       float64 `json:"multiplier"`       // 合约乘数
		IsOpen           bool    `json:"isOpen"`
		CrossMode        bool    `json:"crossMode"`
		OpeningTimestamp int64   `json:"openingTimestamp"`
		SettleCurrency   string  `json:"settleCurrency"`
	}

	if err := json.Unmarshal(data, &positions); err != nil {
		return nil, fmt.Errorf("failed to parse position data: %w", err)
	}

	var result []map[string]any
	for _, pos := range positions {
		if !pos.IsOpen || pos.CurrentQty == 0 {
			continue
		}

		// 转换 symbol 格式
		symbol := t.convertSymbolBack(pos.Symbol)

		// 根据仓位数量确定方向
		// KuCoin：正数量 = 多头，负数量 = 空头
		side := "long"
		qty := pos.CurrentQty
		if qty < 0 {
			side = "short"
			qty = -qty
		}

		// 使用乘数将张数转换为实际数量
		// 仓位数量公式：lots * multiplier
		multiplier := pos.Multiplier
		if multiplier == 0 {
			multiplier = 0.001 // BTC 默认值
		}
		positionAmt := float64(qty) * multiplier

		// 确定保证金模式
		mgnMode := "isolated"
		if pos.CrossMode {
			mgnMode = "cross"
		}

		// 使用 Leverage 字段（设置值），回退到 RealLeverage（有效值），默认 10
		leverage := pos.Leverage
		if leverage == 0 {
			leverage = pos.RealLeverage
		}
		if leverage == 0 {
			leverage = 10 // 默认杠杆
		}

		posMap := map[string]any{
			"symbol":           symbol,
			"positionAmt":      positionAmt,
			"entryPrice":       pos.AvgEntryPrice,
			"markPrice":        pos.MarkPrice,
			"unRealizedProfit": pos.UnrealisedPnl,
			"leverage":         leverage,
			"liquidationPrice": pos.LiquidationPrice,
			"side":             side,
			"mgnMode":          mgnMode,
			"createdTime":      pos.OpeningTimestamp,
		}
		result = append(result, posMap)
	}

	// 更新缓存
	t.positionsCacheMutex.Lock()
	t.cachedPositions = result
	t.positionsCacheTime = time.Now()
	t.positionsCacheMutex.Unlock()

	return result, nil
}

// InvalidatePositionCache 清除仓位缓存
func (t *KuCoinTrader) InvalidatePositionCache() {
	t.positionsCacheMutex.Lock()
	t.cachedPositions = nil
	t.positionsCacheTime = time.Time{}
	t.positionsCacheMutex.Unlock()
}
