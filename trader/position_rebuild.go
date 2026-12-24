package trader

import (
	"fmt"
	"sort"
	"time"
)

// =============================================================================
// 统一仓位重建算法
// 所有交易所都使用同一算法从成交历史重建仓位记录
// =============================================================================

// dustQuantityEpsilon 是残余数量被视为零的阈值，
// 用于吸收 FIFO 成交匹配中的浮点舍入噪声。
const dustQuantityEpsilon = 0.00000001

// openTradeEntry 表示用于仓位跟踪的开仓成交
type openTradeEntry struct {
	Price    float64
	Quantity float64
	Fee      float64
	Time     time.Time
	TradeID  string
}

// positionState 跟踪 symbol+side 组合的未平仓成交
type positionState struct {
	OpenTrades []openTradeEntry
	TotalQty   float64
}

// RebuildPositionsFromTrades 根据成交历史重建完整仓位记录
// 这是所有交易所共用的统一算法
//
// Algorithm:
// 1. 按时间排序成交
// 2. 对每笔成交根据 RealizedPnL 判断是开仓还是平仓
// 3. 开仓成交（RealizedPnL == 0）：加入未平仓成交列表
// 4. 平仓成交（RealizedPnL != 0）：使用 FIFO 匹配未平仓成交，生成仓位记录
//
// 该算法处理：
// - 分批开仓（多笔成交构建一个仓位）
// - 分批平仓（多笔成交关闭一个仓位）
// - 对冲模式（LONG/SHORT）和单向模式（BOTH）
func RebuildPositionsFromTrades(trades []TradeRecord) []ClosedPnLRecord {
	if len(trades) == 0 {
		return nil
	}

	// 按时间排序成交
	sort.Slice(trades, func(i, j int) bool {
		return trades[i].Time.Before(trades[j].Time)
	})

	// 按 symbol_side 跟踪仓位
	positions := make(map[string]*positionState)
	var records []ClosedPnLRecord

	for _, trade := range trades {
		// 确定仓位方向
		side := determinePositionSide(trade)
		if side == "" {
			continue // 跳过无效成交
		}

		key := fmt.Sprintf("%s_%s", trade.Symbol, side)
		if positions[key] == nil {
			positions[key] = &positionState{}
		}
		state := positions[key]

		if trade.RealizedPnL == 0 {
			// 开仓成交：加入未平仓成交列表
			state.OpenTrades = append(state.OpenTrades, openTradeEntry{
				Price:    trade.Price,
				Quantity: trade.Quantity,
				Fee:      trade.Fee,
				Time:     trade.Time,
				TradeID:  trade.TradeID,
			})
			state.TotalQty += trade.Quantity
		} else {
			// 平仓成交：生成仓位记录
			record := buildClosedPosition(trade, side, state)
			if record != nil {
				records = append(records, *record)
			}
		}
	}

	return records
}

// determinePositionSide 根据成交确定仓位方向
func determinePositionSide(trade TradeRecord) string {
	// 对冲模式：直接使用 PositionSide
	switch trade.PositionSide {
	case "LONG", "long":
		return "long"
	case "SHORT", "short":
		return "short"
	}

	// 单向模式（BOTH 或空）：根据成交方向和 RealizedPnL 判断
	if trade.RealizedPnL == 0 {
		// 开仓成交
		if trade.Side == "BUY" || trade.Side == "Buy" {
			return "long"
		} else if trade.Side == "SELL" || trade.Side == "Sell" {
			return "short"
		}
	} else {
		// 平仓成交
		if trade.Side == "BUY" || trade.Side == "Buy" {
			return "short" // 买入平空
		} else if trade.Side == "SELL" || trade.Side == "Sell" {
			return "long" // 卖出平多
		}
	}

	return ""
}

// buildClosedPosition 根据平仓成交构建已平仓记录
func buildClosedPosition(trade TradeRecord, side string, state *positionState) *ClosedPnLRecord {
	var entryPrice float64
	var entryTime time.Time
	var totalEntryFee float64

	if len(state.OpenTrades) > 0 {
		// 使用 FIFO 匹配未平仓成交
		remainingQty := trade.Quantity
		var weightedSum float64
		var matchedQty float64

		for i := 0; i < len(state.OpenTrades) && remainingQty > dustQuantityEpsilon; i++ {
			ot := &state.OpenTrades[i]
			matchQty := ot.Quantity
			if matchQty > remainingQty {
				matchQty = remainingQty
			}

			weightedSum += ot.Price * matchQty
			matchedQty += matchQty
			// 按比例归集入场手续费，并从开仓成交中扣除已消耗部分，
			// 使后续部分平仓不会
			// 重复归集已计算过的手续费。
			feePortion := ot.Fee * (matchQty / ot.Quantity)
			totalEntryFee += feePortion

			if entryTime.IsZero() {
				entryTime = ot.Time
			}

			remainingQty -= matchQty
			ot.Quantity -= matchQty
			ot.Fee -= feePortion

			// 移除已完全消耗的开仓成交
			if ot.Quantity <= dustQuantityEpsilon {
				state.OpenTrades = append(state.OpenTrades[:i], state.OpenTrades[i+1:]...)
				i--
			}
		}

		if matchedQty > dustQuantityEpsilon {
			entryPrice = weightedSum / matchedQty
		}
		state.TotalQty -= trade.Quantity
	}

	// 如果找不到未平仓成交（历史不完整），根据 PnL 反推入场价
	if entryPrice == 0 && trade.Quantity > 0 {
		// 多头：PnL = (exitPrice - entryPrice) * qty
		// 空头：PnL = (entryPrice - exitPrice) * qty
		if side == "long" {
			entryPrice = trade.Price - trade.RealizedPnL/trade.Quantity
		} else {
			entryPrice = trade.Price + trade.RealizedPnL/trade.Quantity
		}
		entryTime = trade.Time // 回退使用平仓时间
	}

	// 校验数据
	if entryPrice <= 0 || trade.Price <= 0 || trade.Quantity <= 0 {
		return nil
	}

	return &ClosedPnLRecord{
		Symbol:      trade.Symbol,
		Side:        side,
		EntryPrice:  entryPrice,
		ExitPrice:   trade.Price,
		Quantity:    trade.Quantity,
		RealizedPnL: trade.RealizedPnL,
		Fee:         trade.Fee + totalEntryFee,
		EntryTime:   entryTime,
		ExitTime:    trade.Time,
		OrderID:     trade.TradeID,
		ExchangeID:  trade.TradeID,
		CloseType:   "unknown",
	}
}
