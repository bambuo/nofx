package trader

import (
	"nofx/market"
	"nofx/store"
	"time"
)

// ============================================================================
// 任务 6：市场状态等级分类
// ============================================================================

// classifyRegimeLevel 根据市场指标确定市场状态等级
// bollingerWidth：布林带宽度百分比
// atr14Pct：ATR14 占当前价格的百分比
func classifyRegimeLevel(bollingerWidth, atr14Pct float64) market.RegimeLevel {
	// 窄幅：Bollinger < 2%，ATR < 1%
	if bollingerWidth < 2.0 && atr14Pct < 1.0 {
		return market.RegimeLevelNarrow
	}

	// 标准：Bollinger 2-3%，ATR 1-2%
	if bollingerWidth <= 3.0 && atr14Pct <= 2.0 {
		return market.RegimeLevelStandard
	}

	// 宽幅：Bollinger 3-4%，ATR 2-3%
	if bollingerWidth <= 4.0 && atr14Pct <= 3.0 {
		return market.RegimeLevelWide
	}

	// 高波动：Bollinger > 4%，ATR > 3%
	return market.RegimeLevelVolatile
}

// getRegimeLeverageLimit 返回市场状态等级的有效杠杆上限
func getRegimeLeverageLimit(level market.RegimeLevel, config *store.GridConfigModel) int {
	switch level {
	case market.RegimeLevelNarrow:
		if config.NarrowRegimeLeverage > 0 {
			return config.NarrowRegimeLeverage
		}
		return 2
	case market.RegimeLevelStandard:
		if config.StandardRegimeLeverage > 0 {
			return config.StandardRegimeLeverage
		}
		return 4
	case market.RegimeLevelWide:
		if config.WideRegimeLeverage > 0 {
			return config.WideRegimeLeverage
		}
		return 3
	case market.RegimeLevelVolatile:
		if config.VolatileRegimeLeverage > 0 {
			return config.VolatileRegimeLeverage
		}
		return 2
	default:
		return 2 // 保守默认值
	}
}

// getRegimePositionLimit 返回市场状态等级的仓位上限百分比
func getRegimePositionLimit(level market.RegimeLevel, config *store.GridConfigModel) float64 {
	switch level {
	case market.RegimeLevelNarrow:
		if config.NarrowRegimePositionPct > 0 {
			return config.NarrowRegimePositionPct
		}
		return 40.0
	case market.RegimeLevelStandard:
		if config.StandardRegimePositionPct > 0 {
			return config.StandardRegimePositionPct
		}
		return 70.0
	case market.RegimeLevelWide:
		if config.WideRegimePositionPct > 0 {
			return config.WideRegimePositionPct
		}
		return 60.0
	case market.RegimeLevelVolatile:
		if config.VolatileRegimePositionPct > 0 {
			return config.VolatileRegimePositionPct
		}
		return 40.0
	default:
		return 40.0 // 保守默认值
	}
}

// ============================================================================
// 任务 7：突破检测
// ============================================================================

// detectBoxBreakout 检查价格是否突破任一箱体级别
// 返回最高突破级别和方向
func detectBoxBreakout(box *market.BoxData) (market.BreakoutLevel, string) {
	if box == nil {
		return market.BreakoutNone, ""
	}

	price := box.CurrentPrice

	// 先检查长期箱体（最高优先级）
	if price > box.LongUpper {
		return market.BreakoutLong, "up"
	}
	if price < box.LongLower {
		return market.BreakoutLong, "down"
	}

	// 检查中期箱体
	if price > box.MidUpper {
		return market.BreakoutMid, "up"
	}
	if price < box.MidLower {
		return market.BreakoutMid, "down"
	}

	// 检查短期箱体
	if price > box.ShortUpper {
		return market.BreakoutShort, "up"
	}
	if price < box.ShortLower {
		return market.BreakoutShort, "down"
	}

	return market.BreakoutNone, ""
}

// ============================================================================
// 任务 8：突破确认逻辑
// ============================================================================

const BreakoutConfirmRequired = 3 // 3 根 K 线确认突破

// BreakoutState 跟踪当前突破状态
type BreakoutState struct {
	Level        market.BreakoutLevel
	Direction    string
	ConfirmCount int
	StartTime    time.Time
}

// confirmBreakout 更新突破状态，确认突破时返回 true
func confirmBreakout(state *BreakoutState, currentLevel market.BreakoutLevel, direction string) bool {
	// 如果价格回到箱体内，重置状态
	if currentLevel == market.BreakoutNone {
		state.ConfirmCount = 0
		state.Level = market.BreakoutNone
		state.Direction = ""
		return false
	}

	// 如果同一突破持续，增加计数
	if state.Level == currentLevel && state.Direction == direction {
		state.ConfirmCount++
	} else {
		// 新的突破，重置计数
		state.Level = currentLevel
		state.Direction = direction
		state.ConfirmCount = 1
		state.StartTime = time.Now()
	}

	return state.ConfirmCount >= BreakoutConfirmRequired
}

// ============================================================================
// 任务 9：突破处理
// ============================================================================

// BreakoutAction 表示突破时应采取的动作
type BreakoutAction int

const (
	BreakoutActionNone           BreakoutAction = iota
	BreakoutActionReducePosition                // 短期箱体突破：降至 50%
	BreakoutActionPauseGrid                     // 中期箱体突破：暂停网格 + 撤销订单
	BreakoutActionCloseAll                      // 长期箱体突破：暂停 + 撤单 + 全部平仓
)

// getBreakoutAction 返回突破级别对应的动作
func getBreakoutAction(level market.BreakoutLevel) BreakoutAction {
	switch level {
	case market.BreakoutShort:
		return BreakoutActionReducePosition
	case market.BreakoutMid:
		return BreakoutActionPauseGrid
	case market.BreakoutLong:
		return BreakoutActionCloseAll
	default:
		return BreakoutActionNone
	}
}

// ============================================================================
// 任务 10：网格方向调整
// ============================================================================

const (
	// BreakoutActionAdjustDirection 根据突破调整网格方向
	BreakoutActionAdjustDirection BreakoutAction = 4
)

// determineGridDirection 根据箱体突破确定新的网格方向
// currentDirection：当前网格方向
// breakoutLevel：被突破的箱体级别（short/mid/long）
// direction：突破方向（"up" 或 "down"）
// 返回：新的网格方向
func determineGridDirection(box *market.BoxData, currentDirection market.GridDirection, breakoutLevel market.BreakoutLevel, direction string) market.GridDirection {
	if box == nil {
		return currentDirection
	}

	price := box.CurrentPrice

	switch breakoutLevel {
	case market.BreakoutShort:
		// 短期箱体突破：偏置方向
		// 仍在中箱体内，因此还不是完整趋势
		if direction == "up" {
			return market.GridDirectionLongBias
		}
		return market.GridDirectionShortBias

	case market.BreakoutMid:
		// 中期箱体突破：完整方向
		// 走势更显著，完全转向
		if direction == "up" {
			return market.GridDirectionLong
		}
		return market.GridDirectionShort

	case market.BreakoutLong:
		// 长期箱体突破：由现有紧急逻辑处理
		// 返回当前方向，交给现有处理器处理
		return currentDirection

	case market.BreakoutNone:
		// 无突破 —— 检查是否应恢复到中性
		return determineRecoveryDirection(price, box, currentDirection)

	default:
		return currentDirection
	}
}

// determineRecoveryDirection 判断网格方向是否应恢复到中性
// 实现渐进恢复逻辑：long → long_bias → neutral ← short_bias ← short
func determineRecoveryDirection(price float64, box *market.BoxData, currentDirection market.GridDirection) market.GridDirection {
	// 检查价格是否回到短期箱体内
	insideShortBox := price >= box.ShortLower && price <= box.ShortUpper

	if !insideShortBox {
		// 仍在短期箱体外，保持当前方向
		return currentDirection
	}

	// 价格进入短期箱体，开始向中性恢复
	switch currentDirection {
	case market.GridDirectionLong:
		// 完整多头 → 偏多
		return market.GridDirectionLongBias
	case market.GridDirectionLongBias:
		// 偏多 → 中性
		return market.GridDirectionNeutral
	case market.GridDirectionShort:
		// 完整空头 → 偏空
		return market.GridDirectionShortBias
	case market.GridDirectionShortBias:
		// 偏空 → 中性
		return market.GridDirectionNeutral
	default:
		return currentDirection
	}
}

// getBreakoutActionWithDirection 返回突破级别对应的动作
// 当启用方向调整时
func getBreakoutActionWithDirection(level market.BreakoutLevel, enableDirectionAdjust bool) BreakoutAction {
	if !enableDirectionAdjust {
		// 回退到原行为
		return getBreakoutAction(level)
	}

	switch level {
	case market.BreakoutShort:
		// 启用方向调整时短期箱体突破：调整方向而非减仓
		return BreakoutActionAdjustDirection
	case market.BreakoutMid:
		// 启用方向调整时中期箱体突破：调整为完整方向
		return BreakoutActionAdjustDirection
	case market.BreakoutLong:
		// 长期箱体突破：始终触发紧急处理
		return BreakoutActionCloseAll
	default:
		return BreakoutActionNone
	}
}

// shouldRecoverDirection 检查当前网格方向是否应开始向中性恢复
func shouldRecoverDirection(box *market.BoxData, currentDirection market.GridDirection) bool {
	if box == nil || currentDirection == market.GridDirectionNeutral {
		return false
	}

	price := box.CurrentPrice
	// 检查价格是否回到短期箱体内
	return price >= box.ShortLower && price <= box.ShortUpper
}
