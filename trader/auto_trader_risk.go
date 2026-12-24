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
	at.startDrawdownMonitorContext(context.Background())
}

func (at *AutoTrader) startDrawdownMonitorContext(ctx context.Context) {
	at.monitorWg.Go(func() {

		ticker := time.NewTicker(1 * time.Minute) // 每分钟检查
		defer ticker.Stop()

		logger.Info("📊 已启动仓位回撤监控（每分钟检查）")

		for {
			select {
			case <-ticker.C:
				at.checkPositionDrawdownContext(ctx)
			case <-ctx.Done():
				logger.Info("⏹ 已停止仓位回撤监控")
				return
			}
		}
	})
}

// checkPositionDrawdown 检查仓位回撤情况
func (at *AutoTrader) checkPositionDrawdown() {
	at.checkPositionDrawdownContext(context.Background())
}

func (at *AutoTrader) checkPositionDrawdownContext(ctx context.Context) {
	// 获取当前仓位
	positions, err := at.executionVenue().Positions(ctx)
	if err != nil {
		logger.Infof("❌ 回撤监控：获取仓位失败：%v", err)
		return
	}

	for _, pos := range positions {
		symbol := pos.Instrument.Symbol
		side := pos.Side.String()
		entryPrice := pos.EntryPrice.Decimal().InexactFloat64()
		markPrice := pos.MarkPrice.Decimal().InexactFloat64()
		// 守卫：入场价为零时跳过（防止除零 panic）
		if entryPrice <= 0 {
			logger.Warnf("⚠️ 回撤监控：%s %s 的入场价为零，跳过", symbol, side)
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
			logger.Infof("🚨 已触发回撤平仓条件：%s %s | 当前收益：%.2f%% | 峰值收益：%.2f%% | 回撤：%.2f%%",
				symbol, side, currentPnLPct, peakPnLPct, drawdownPct)

			// 执行平仓
			if err := at.emergencyClosePositionContext(ctx, symbol, side); err != nil {
				logger.Infof("❌ 回撤平仓失败（%s %s）：%v", symbol, side, err)
			} else {
				logger.Infof("✅ 回撤平仓成功：%s %s", symbol, side)
				// 平仓后清除此仓位的缓存
				at.ClearPeakPnLCache(symbol, side)
			}
		} else if currentPnLPct > 5.0 {
			// 记录接近平仓条件的情况（用于调试）
			logger.Infof("📊 回撤监控：%s %s | 收益：%.2f%% | 峰值：%.2f%% | 回撤：%.2f%%",
				symbol, side, currentPnLPct, peakPnLPct, drawdownPct)
		}
	}
}

// emergencyClosePosition 紧急平仓函数
func (at *AutoTrader) emergencyClosePosition(symbol, side string) error {
	return at.emergencyClosePositionContext(context.Background(), symbol, side)
}

func (at *AutoTrader) emergencyClosePositionContext(ctx context.Context, symbol, side string) error {
	positionSide, err := tradingdomain.ParsePositionSide(side)
	if err != nil {
		return fmt.Errorf("unknown position direction %q: %w", side, err)
	}
	key := tradingdomain.DeriveIdempotencyKey("emergency-close", at.id, symbol, side, fmt.Sprintf("%d", at.cycleNumber+1))
	intent, err := tradingdomain.NewMarketCloseIntent(at.executionVenueName(), symbol, key.String(), positionSide, tradingdomain.ZeroQuantity())
	if err != nil {
		return err
	}
	report, err := at.submitOrder(ctx, intent)
	if err != nil {
		return err
	}
	if positionSide == tradingdomain.PositionLong {
		logger.Infof("✅ 紧急平多成功，订单 ID：%s", report.VenueOrderID)
	} else {
		logger.Infof("✅ 紧急平空成功，订单 ID：%s", report.VenueOrderID)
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
