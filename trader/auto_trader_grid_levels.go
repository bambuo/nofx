package trader

import (
	"math"
	griddomain "nofx/domain/grid"
	"nofx/kernel"
	"nofx/logger"
	"nofx/market"
	"nofx/store"
)

// ============================================================================
// 网格价位计算与再平衡
// ============================================================================

// calculateDefaultBounds 根据价格计算默认边界
func (at *AutoTrader) calculateDefaultBounds(price float64, config *store.GridStrategyConfig) {
	// 默认：相对当前价格 +/-3%
	multiplier := 0.03 * float64(config.GridCount) / 10
	at.gridState.UpperPrice = price * (1 + multiplier)
	at.gridState.LowerPrice = price * (1 - multiplier)
}

// calculateATRBounds 使用 ATR 计算边界
func (at *AutoTrader) calculateATRBounds(price float64, mktData *market.Data, config *store.GridStrategyConfig) {
	atr := 0.0
	if mktData.LongerTermContext != nil {
		atr = mktData.LongerTermContext.ATR14
	}

	if atr <= 0 {
		at.calculateDefaultBounds(price, config)
		return
	}

	multiplier := config.ATRMultiplier
	if multiplier <= 0 {
		multiplier = 2.0
	}

	halfRange := atr * multiplier
	at.gridState.UpperPrice = price + halfRange
	at.gridState.LowerPrice = price - halfRange
}

// initializeGridLevels 创建网格价位结构
func (at *AutoTrader) initializeGridLevels(currentPrice float64, config *store.GridStrategyConfig) {
	levels := make([]kernel.GridLevelInfo, config.GridCount)
	totalWeight := 0.0
	weights := make([]float64, config.GridCount)

	// 根据分布计算权重
	for i := 0; i < config.GridCount; i++ {
		switch config.Distribution {
		case "gaussian":
			// 高斯分布 —— 中间权重更大
			center := float64(config.GridCount-1) / 2
			sigma := float64(config.GridCount) / 4
			weights[i] = math.Exp(-math.Pow(float64(i)-center, 2) / (2 * sigma * sigma))
		case "pyramid":
			// 金字塔分布 —— 底部权重更大
			weights[i] = float64(config.GridCount - i)
		default: // uniform
			weights[i] = 1.0
		}
		totalWeight += weights[i]
	}

	// 创建价位
	for i := 0; i < config.GridCount; i++ {
		price := at.gridState.LowerPrice + float64(i)*at.gridState.GridSpacing
		allocatedUSD := config.TotalInvestment * weights[i] / totalWeight

		// 确定初始方向（低于当前价 = 买入，高于当前价 = 卖出）
		side := griddomain.SideBuy
		if price > currentPrice {
			side = griddomain.SideSell
		}

		levels[i] = kernel.GridLevelInfo{
			Index:        i,
			Price:        price,
			State:        griddomain.LevelEmpty,
			Side:         side,
			AllocatedUSD: allocatedUSD,
		}
	}

	at.gridState.Levels = levels

	// 如启用则按方向分配买卖侧
	if config.EnableDirectionAdjust {
		at.applyGridDirection(currentPrice)
	}
}

// applyGridDirection 根据当前方向调整网格价位买卖侧
// 根据方向偏置比例重新分配买卖价位数量
func (at *AutoTrader) applyGridDirection(currentPrice float64) {
	config := at.gridState.Config
	direction := at.gridState.CurrentDirection

	// 从配置获取偏置比例，默认 0.7（70%/30%）
	biasRatio := config.DirectionBiasRatio
	if biasRatio <= 0 || biasRatio > 1 {
		biasRatio = 0.7
	}

	buyRatio, _ := direction.GetBuySellRatio(biasRatio)

	// 根据方向计算买入与卖出价位数量
	totalLevels := len(at.gridState.Levels)
	targetBuyLevels := int(float64(totalLevels) * buyRatio)

	// 中性：按价格位置分配（下方买入、上方卖出）
	if direction == market.GridDirectionNeutral {
		for i := range at.gridState.Levels {
			if at.gridState.Levels[i].Price <= currentPrice {
				at.gridState.Levels[i].Side = griddomain.SideBuy
			} else {
				at.gridState.Levels[i].Side = griddomain.SideSell
			}
		}
		return
	}

	// 多 / 偏多：更多买入价位
	// 空 / 偏空：更多卖出价位
	switch direction {
	case market.GridDirectionLong:
		// 100% 买入 —— 所有价位均为买入
		for i := range at.gridState.Levels {
			at.gridState.Levels[i].Side = griddomain.SideBuy
		}

	case market.GridDirectionShort:
		// 100% 卖出 —— 所有价位均为卖出
		for i := range at.gridState.Levels {
			at.gridState.Levels[i].Side = griddomain.SideSell
		}

	case market.GridDirectionLongBias, market.GridDirectionShortBias:
		// 根据相对当前价格的位置分配买卖侧
		// 偏多：保留所有下方价位为买入，并将部分上方价位转为买入
		// 偏空：保留所有上方价位为卖出，并将部分下方价位转为卖出
		buyCount := 0
		sellCount := 0

		for i := range at.gridState.Levels {
			needMoreBuys := buyCount < targetBuyLevels
			needMoreSells := sellCount < (totalLevels - targetBuyLevels)

			if at.gridState.Levels[i].Price <= currentPrice {
				// 价位低于或等于当前价格
				if needMoreBuys {
					at.gridState.Levels[i].Side = griddomain.SideBuy
					buyCount++
				} else {
					at.gridState.Levels[i].Side = griddomain.SideSell
					sellCount++
				}
			} else {
				// 价位高于当前价格
				if needMoreSells && direction == market.GridDirectionShortBias {
					at.gridState.Levels[i].Side = griddomain.SideSell
					sellCount++
				} else if needMoreBuys && direction == market.GridDirectionLongBias {
					at.gridState.Levels[i].Side = griddomain.SideBuy
					buyCount++
				} else if needMoreSells {
					at.gridState.Levels[i].Side = griddomain.SideSell
					sellCount++
				} else {
					at.gridState.Levels[i].Side = griddomain.SideBuy
					buyCount++
				}
			}
		}
	}

	logger.Infof("[Grid] Applied direction %s: buy_ratio=%.0f%%, levels reconfigured",
		direction, buyRatio*100)
}

// checkGridSkew 检查网格是否严重偏斜（一侧成交过多）
// 返回：(skewed bool, buyFilledCount int, sellFilledCount int)
func (at *AutoTrader) checkGridSkew() (bool, int, int) {
	at.gridState.mu.RLock()
	defer at.gridState.mu.RUnlock()

	buyFilled := 0
	sellFilled := 0
	buyEmpty := 0
	sellEmpty := 0

	for _, level := range at.gridState.Levels {
		if level.Side == griddomain.SideBuy {
			if level.State == griddomain.LevelFilled {
				buyFilled++
			} else if level.State == griddomain.LevelEmpty {
				buyEmpty++
			}
		} else {
			if level.State == griddomain.LevelFilled {
				sellFilled++
			} else if level.State == griddomain.LevelEmpty {
				sellEmpty++
			}
		}
	}

	// 如果一侧成交数是另一侧的 3 倍，或一侧完全为空，则网格偏斜
	// （一侧为空的情况）
	skewed := false
	if buyFilled > 0 && sellFilled == 0 && sellEmpty > 5 {
		skewed = true // 所有买单已成交，无卖单
	} else if sellFilled > 0 && buyFilled == 0 && buyEmpty > 5 {
		skewed = true // 所有卖单已成交，无买单
	} else if buyFilled >= 3*sellFilled && buyFilled > 5 {
		skewed = true
	} else if sellFilled >= 3*buyFilled && sellFilled > 5 {
		skewed = true
	}

	return skewed, buyFilled, sellFilled
}

// autoAdjustGrid 在严重偏斜时自动调整网格
func (at *AutoTrader) autoAdjustGrid() {
	skewed, buyFilled, sellFilled := at.checkGridSkew()
	if !skewed {
		return
	}

	logger.Warnf("[Grid] Grid heavily skewed: buy_filled=%d, sell_filled=%d. Auto-adjusting...",
		buyFilled, sellFilled)

	gridConfig := at.config.StrategyConfig.GridConfig

	// 获取当前价格
	currentPrice, err := at.trader.GetMarketPrice(gridConfig.Symbol)
	if err != nil {
		logger.Errorf("[Grid] Failed to get price for auto-adjust: %v", err)
		return
	}

	// 检查价格是否接近网格边界
	at.gridState.mu.RLock()
	upper := at.gridState.UpperPrice
	lower := at.gridState.LowerPrice
	at.gridState.mu.RUnlock()

	// 仅当价格显著移动（> 网格范围的 30%）时调整
	gridRange := upper - lower
	midPrice := (upper + lower) / 2
	priceDeviation := math.Abs(currentPrice - midPrice)

	if priceDeviation < gridRange*0.3 {
		return // 价格仍在中心附近，不调整
	}

	logger.Infof("[Grid] Adjusting grid around new price $%.2f", currentPrice)

	// 先撤销现有订单（在获取状态修改锁之前）
	if err := at.cancelAllGridOrders(); err != nil {
		logger.Errorf("[Grid] Failed to cancel orders during auto-adjust: %v", err)
		return
	}

	// 关键修复：整个调整操作期间持锁以确保原子性
	at.gridState.mu.Lock()
	defer at.gridState.mu.Unlock()

	// 关键修复：以当前价格为中心重新计算网格边界
	// 使用与 InitializeGrid() 相同的逻辑 —— 基于 ATR 或默认百分比
	if gridConfig.UseATRBounds {
		// 尝试获取用于计算边界的 ATR
		mktData, err := market.GetWithTimeframes(gridConfig.Symbol, []string{"4h"}, "4h", 20)
		if err != nil {
			logger.Warnf("[Grid] Failed to get market data for ATR during adjust: %v, using default bounds", err)
			at.calculateDefaultBoundsLocked(currentPrice, gridConfig)
		} else {
			at.calculateATRBoundsLocked(currentPrice, mktData, gridConfig)
		}
	} else {
		// 使用默认边界计算（按网格数量缩放）
		at.calculateDefaultBoundsLocked(currentPrice, gridConfig)
	}

	// 根据新边界重新计算网格间距
	at.gridState.GridSpacing = (at.gridState.UpperPrice - at.gridState.LowerPrice) / float64(gridConfig.GridCount-1)

	logger.Infof("[Grid] New bounds: $%.2f - $%.2f, spacing: $%.2f",
		at.gridState.LowerPrice, at.gridState.UpperPrice, at.gridState.GridSpacing)

	at.rebuildGridLevelsLocked(currentPrice, gridConfig)
}

// 将每个未平仓仓位带到不同的新价位，包括任何尚未确认的
// 平仓确认。调用方必须先对已撤销的入场单完成对账。
func (at *AutoTrader) rebuildGridLevelsLocked(price float64, config *store.GridStrategyConfig) {
	previous := at.gridState.Levels
	for _, l := range previous {
		if l.HasWorkingEntry() {
			logger.Warnf("[Grid] Deferring rebuild during order submission or confirmation")
			return
		}
	}
	at.initializeGridLevelsLocked(price, config)
	for _, old := range previous {
		if old.State != griddomain.LevelFilled {
			continue
		}
		closest := -1
		distance := math.MaxFloat64
		for i, next := range at.gridState.Levels {
			if next.State != griddomain.LevelEmpty {
				continue
			}
			if d := math.Abs(next.Price - old.PositionEntry); d < distance {
				closest, distance = i, d
			}
		}
		if closest < 0 {
			at.gridState.Levels = previous
			logger.Errorf("[Grid] Cannot fit all open positions into the new grid")
			return
		}
		next := &at.gridState.Levels[closest]
		next.State = old.State
		next.Side = old.Side
		next.PositionEntry = old.PositionEntry
		next.PositionSize = old.PositionSize
		next.UnrealizedPnL = old.UnrealizedPnL
		next.CloseClientIndex = old.CloseClientIndex
		next.CloseOrderID = old.CloseOrderID
	}
}

// calculateDefaultBoundsLocked 计算默认边界（调用方必须持锁）
func (at *AutoTrader) calculateDefaultBoundsLocked(price float64, config *store.GridStrategyConfig) {
	// 默认：相对当前价格 +/-3%，按网格数量缩放
	multiplier := 0.03 * float64(config.GridCount) / 10
	at.gridState.UpperPrice = price * (1 + multiplier)
	at.gridState.LowerPrice = price * (1 - multiplier)
}

// calculateATRBoundsLocked 使用 ATR 计算边界（调用方必须持锁）
func (at *AutoTrader) calculateATRBoundsLocked(price float64, mktData *market.Data, config *store.GridStrategyConfig) {
	atr := 0.0
	if mktData.LongerTermContext != nil {
		atr = mktData.LongerTermContext.ATR14
	}

	if atr <= 0 {
		at.calculateDefaultBoundsLocked(price, config)
		return
	}

	multiplier := config.ATRMultiplier
	if multiplier <= 0 {
		multiplier = 2.0
	}

	halfRange := atr * multiplier
	at.gridState.UpperPrice = price + halfRange
	at.gridState.LowerPrice = price - halfRange
}

// initializeGridLevelsLocked 创建网格价位结构（调用方必须持锁）
func (at *AutoTrader) initializeGridLevelsLocked(currentPrice float64, config *store.GridStrategyConfig) {
	levels := make([]kernel.GridLevelInfo, config.GridCount)
	totalWeight := 0.0
	weights := make([]float64, config.GridCount)

	// 根据分布计算权重
	for i := 0; i < config.GridCount; i++ {
		switch config.Distribution {
		case "gaussian":
			// 高斯分布 —— 中间权重更大
			center := float64(config.GridCount-1) / 2
			sigma := float64(config.GridCount) / 4
			weights[i] = math.Exp(-math.Pow(float64(i)-center, 2) / (2 * sigma * sigma))
		case "pyramid":
			// 金字塔分布 —— 底部权重更大
			weights[i] = float64(config.GridCount - i)
		default: // uniform
			weights[i] = 1.0
		}
		totalWeight += weights[i]
	}

	// 创建价位
	for i := 0; i < config.GridCount; i++ {
		price := at.gridState.LowerPrice + float64(i)*at.gridState.GridSpacing
		allocatedUSD := config.TotalInvestment * weights[i] / totalWeight

		// 确定初始方向（低于当前价 = 买入，高于当前价 = 卖出）
		side := griddomain.SideBuy
		if price > currentPrice {
			side = griddomain.SideSell
		}

		levels[i] = kernel.GridLevelInfo{
			Index:        i,
			Price:        price,
			State:        griddomain.LevelEmpty,
			Side:         side,
			AllocatedUSD: allocatedUSD,
		}
	}

	at.gridState.Levels = levels

	// 如启用则按方向分配买卖侧（注意：调用方持锁）
	if config.EnableDirectionAdjust {
		at.applyGridDirectionLocked(currentPrice)
	}
}

// applyGridDirectionLocked 根据当前方向调整网格价位买卖侧（调用方必须持锁）
func (at *AutoTrader) applyGridDirectionLocked(currentPrice float64) {
	config := at.gridState.Config
	direction := at.gridState.CurrentDirection

	// 从配置获取偏置比例，默认 0.7（70%/30%）
	biasRatio := config.DirectionBiasRatio
	if biasRatio <= 0 || biasRatio > 1 {
		biasRatio = 0.7
	}

	buyRatio, _ := direction.GetBuySellRatio(biasRatio)

	// 中性：按价格位置分配（下方买入、上方卖出）
	if direction == market.GridDirectionNeutral {
		for i := range at.gridState.Levels {
			if at.gridState.Levels[i].Price <= currentPrice {
				at.gridState.Levels[i].Side = griddomain.SideBuy
			} else {
				at.gridState.Levels[i].Side = griddomain.SideSell
			}
		}
		return
	}

	totalLevels := len(at.gridState.Levels)
	targetBuyLevels := int(float64(totalLevels) * buyRatio)

	switch direction {
	case market.GridDirectionLong:
		for i := range at.gridState.Levels {
			at.gridState.Levels[i].Side = griddomain.SideBuy
		}

	case market.GridDirectionShort:
		for i := range at.gridState.Levels {
			at.gridState.Levels[i].Side = griddomain.SideSell
		}

	case market.GridDirectionLongBias, market.GridDirectionShortBias:
		buyCount := 0
		sellCount := 0

		for i := range at.gridState.Levels {
			needMoreBuys := buyCount < targetBuyLevels
			needMoreSells := sellCount < (totalLevels - targetBuyLevels)

			if at.gridState.Levels[i].Price <= currentPrice {
				if needMoreBuys {
					at.gridState.Levels[i].Side = griddomain.SideBuy
					buyCount++
				} else {
					at.gridState.Levels[i].Side = griddomain.SideSell
					sellCount++
				}
			} else {
				if needMoreSells && direction == market.GridDirectionShortBias {
					at.gridState.Levels[i].Side = griddomain.SideSell
					sellCount++
				} else if needMoreBuys && direction == market.GridDirectionLongBias {
					at.gridState.Levels[i].Side = griddomain.SideBuy
					buyCount++
				} else if needMoreSells {
					at.gridState.Levels[i].Side = griddomain.SideSell
					sellCount++
				} else {
					at.gridState.Levels[i].Side = griddomain.SideBuy
					buyCount++
				}
			}
		}
	}
}
