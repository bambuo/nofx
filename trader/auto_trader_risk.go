package trader

import (
	"context"
	"fmt"
	"maps"
	tradingdomain "nofx/domain/trading"
	"nofx/logger"
	"time"
)

// startDrawdownMonitor 启动回撤监控
func (at *AutoTrader) startDrawdownMonitor() {
	at.monitorWg.Go(func() {

		ticker := time.NewTicker(1 * time.Minute) // 每分钟检查
		defer ticker.Stop()

		logger.Info("📊 Started position drawdown monitoring (check every minute)")

		for {
			select {
			case <-ticker.C:
				at.checkPositionDrawdown()
			case <-at.stopMonitorCh:
				logger.Info("⏹ Stopped position drawdown monitoring")
				return
			}
		}
	})
}

// checkPositionDrawdown 检查仓位回撤情况
func (at *AutoTrader) checkPositionDrawdown() {
	// 获取当前仓位
	positions, err := at.executionVenue().Positions(context.Background())
	if err != nil {
		logger.Infof("❌ Drawdown monitoring: failed to get positions: %v", err)
		return
	}

	for _, pos := range positions {
		symbol := pos.Instrument.Symbol
		side := pos.Side.String()
		entryPrice := pos.EntryPrice.Decimal().InexactFloat64()
		markPrice := pos.MarkPrice.Decimal().InexactFloat64()
		// 守卫：入场价为零时跳过（防止除零 panic）
		if entryPrice <= 0 {
			logger.Warnf("⚠️ Drawdown monitoring: %s %s has zero entry price, skipping", symbol, side)
			continue
		}

		// 计算当前盈亏百分比
		leverage := pos.Leverage
		if leverage <= 0 {
			leverage = 10
		}

		var currentPnLPct float64
		if side == "long" {
			currentPnLPct = ((markPrice - entryPrice) / entryPrice) * float64(leverage) * 100
		} else {
			currentPnLPct = ((entryPrice - markPrice) / entryPrice) * float64(leverage) * 100
		}

		// 构造唯一仓位标识（区分多/空）
		posKey := symbol + "_" + side

		// 获取该仓位的历史峰值利润
		at.peakPnLCacheMutex.RLock()
		peakPnLPct, exists := at.peakPnLCache[posKey]
		at.peakPnLCacheMutex.RUnlock()

		if !exists {
			// 如果没有历史峰值记录，使用当前盈亏作为初始值
			peakPnLPct = currentPnLPct
			at.UpdatePeakPnL(symbol, side, currentPnLPct)
		} else {
			// 更新峰值缓存
			at.UpdatePeakPnL(symbol, side, currentPnLPct)
		}

		// 计算回撤（从峰值的下降幅度）
		var drawdownPct float64
		if peakPnLPct > 0 && currentPnLPct < peakPnLPct {
			drawdownPct = ((peakPnLPct - currentPnLPct) / peakPnLPct) * 100
		}

		// 检查平仓条件：利润 > 5% 且回撤 >= 40%
		if currentPnLPct > 5.0 && drawdownPct >= 40.0 {
			logger.Infof("🚨 Drawdown close position condition triggered: %s %s | Current profit: %.2f%% | Peak profit: %.2f%% | Drawdown: %.2f%%",
				symbol, side, currentPnLPct, peakPnLPct, drawdownPct)

			// 执行平仓
			if err := at.emergencyClosePosition(symbol, side); err != nil {
				logger.Infof("❌ Drawdown close position failed (%s %s): %v", symbol, side, err)
			} else {
				logger.Infof("✅ Drawdown close position succeeded: %s %s", symbol, side)
				// 平仓后清除此仓位的缓存
				at.ClearPeakPnLCache(symbol, side)
			}
		} else if currentPnLPct > 5.0 {
			// 记录接近平仓条件的情况（用于调试）
			logger.Infof("📊 Drawdown monitoring: %s %s | Profit: %.2f%% | Peak: %.2f%% | Drawdown: %.2f%%",
				symbol, side, currentPnLPct, peakPnLPct, drawdownPct)
		}
	}
}

// emergencyClosePosition 紧急平仓函数
func (at *AutoTrader) emergencyClosePosition(symbol, side string) error {
	switch side {
	case "long":
		order, err := at.trader.CloseLong(symbol, 0) // 0 = 全部平仓
		if err != nil {
			return err
		}
		logger.Infof("✅ Emergency close long position succeeded, order ID: %v", order["orderId"])
	case "short":
		order, err := at.trader.CloseShort(symbol, 0) // 0 = 全部平仓
		if err != nil {
			return err
		}
		logger.Infof("✅ Emergency close short position succeeded, order ID: %v", order["orderId"])
	default:
		return fmt.Errorf("unknown position direction: %s", side)
	}

	return nil
}

// GetPeakPnLCache 获取峰值利润缓存
func (at *AutoTrader) GetPeakPnLCache() map[string]float64 {
	at.peakPnLCacheMutex.RLock()
	defer at.peakPnLCacheMutex.RUnlock()

	// 返回缓存副本
	cache := make(map[string]float64)
	maps.Copy(cache, at.peakPnLCache)
	return cache
}

// UpdatePeakPnL 更新峰值利润缓存
func (at *AutoTrader) UpdatePeakPnL(symbol, side string, currentPnLPct float64) {
	at.peakPnLCacheMutex.Lock()
	defer at.peakPnLCacheMutex.Unlock()

	posKey := symbol + "_" + side
	if peak, exists := at.peakPnLCache[posKey]; exists {
		// 更新峰值（多头取较大值；空头 currentPnLPct 为负值，也同样比较）
		if currentPnLPct > peak {
			at.peakPnLCache[posKey] = currentPnLPct
		}
	} else {
		// 首次记录
		at.peakPnLCache[posKey] = currentPnLPct
	}
}

// ClearPeakPnLCache 清除指定仓位的峰值缓存
func (at *AutoTrader) ClearPeakPnLCache(symbol, side string) {
	at.peakPnLCacheMutex.Lock()
	defer at.peakPnLCacheMutex.Unlock()

	posKey := symbol + "_" + side
	delete(at.peakPnLCache, posKey)
}

// ============================================================================
// 风控辅助函数
// ============================================================================

func (at *AutoTrader) riskPolicy() tradingdomain.RiskPolicy {
	if at.strategySpec != nil && at.strategySpec.AI() != nil {
		return at.strategySpec.AI().RiskPolicy()
	}
	limits := tradingdomain.DefaultRiskLimits()
	if at.config.StrategyConfig != nil {
		rc := at.config.StrategyConfig.RiskControl
		limits.MaxPositions = rc.MaxPositions
		limits.MajorMaxLeverage = rc.BTCETHMaxLeverage
		limits.AltcoinMaxLeverage = rc.AltcoinMaxLeverage
		limits.MajorMaxPositionValueRatio = rc.BTCETHMaxPositionValueRatio
		limits.AltcoinMaxPositionValueRatio = rc.AltcoinMaxPositionValueRatio
		limits.MinPositionSizeUSD = rc.MinPositionSize
		limits.MinRiskRewardRatio = rc.MinRiskRewardRatio
	}
	return tradingdomain.NewRiskPolicy(limits)
}

// getSideFromAction 将订单动作转换为买卖方向（BUY/SELL）
func getSideFromAction(action string) string {
	switch action {
	case "open_long", "close_short":
		return "BUY"
	case "open_short", "close_long":
		return "SELL"
	default:
		return "BUY"
	}
}
