package trader

import (
	"context"
	"fmt"
	"math"
	"nofx/kernel"
	"nofx/logger"
	"nofx/market"
	"nofx/store"
	"nofx/telemetry"
	"time"
)

// saveEquitySnapshot 独立保存净值快照（用于绘制收益曲线，与 AI 决策解耦）
func (at *AutoTrader) saveEquitySnapshot(ctx *kernel.Context) {
	if at.store == nil || ctx == nil {
		return
	}

	snapshot := &store.EquitySnapshot{
		TraderID:         at.id,
		Timestamp:        time.Now().UTC(),
		TotalEquity:      ctx.Account.TotalEquity,
		Balance:          ctx.Account.TotalEquity - ctx.Account.UnrealizedPnL,
		AvailableBalance: ctx.Account.AvailableBalance,
		UnrealizedPnL:    ctx.Account.UnrealizedPnL,
		PositionCount:    ctx.Account.PositionCount,
		MarginUsedPct:    ctx.Account.MarginUsedPct,
	}

	if err := at.store.Equity().Save(snapshot); err != nil {
		logger.Infof("⚠️ Failed to save equity snapshot: %v", err)
	}
}

// saveDecision 将 AI 决策日志保存到数据库（仅记录 AI 输入/输出，用于调试）
func (at *AutoTrader) saveDecision(record *store.DecisionRecord) error {
	if at.store == nil {
		return nil
	}

	at.cycleNumber++
	record.CycleNumber = at.cycleNumber
	record.TraderID = at.id

	if record.Timestamp.IsZero() {
		record.Timestamp = time.Now().UTC()
	}

	if err := at.store.Decision().LogDecision(record); err != nil {
		logger.Infof("⚠️ Failed to save decision record: %v", err)
		return err
	}

	logger.Infof("📝 Decision record saved: trader=%s, cycle=%d", at.id, at.cycleNumber)
	return nil
}

// GetStatus 获取系统状态（供 API）
func (at *AutoTrader) GetStatus() map[string]any {
	aiProvider := "DeepSeek"
	if at.config.UseQwen {
		aiProvider = "Qwen"
	}

	at.isRunningMutex.RLock()
	isRunning := at.isRunning
	at.isRunningMutex.RUnlock()

	result := map[string]any{
		"trader_id":       at.id,
		"trader_name":     at.name,
		"ai_model":        at.aiModel,
		"exchange":        at.exchange,
		"is_running":      isRunning,
		"start_time":      at.startTime.Format(time.RFC3339),
		"runtime_minutes": int(time.Since(at.startTime).Minutes()),
		"call_count":      at.callCount,
		"initial_balance": at.initialBalance,
		"scan_interval":   at.config.ScanInterval.String(),
		"stop_until":      at.stopUntil.Format(time.RFC3339),
		"last_reset_time": at.lastResetTime.Format(time.RFC3339),
		"ai_provider":     aiProvider,
	}

	// 添加策略信息
	if at.config.StrategyConfig != nil {
		result["strategy_type"] = at.config.StrategyConfig.StrategyType
		if at.config.StrategyConfig.GridConfig != nil {
			result["grid_symbol"] = at.config.StrategyConfig.GridConfig.Symbol
		}
	}

	return result
}

// GetAccountInfo 获取账户信息（供 API）
func (at *AutoTrader) GetAccountInfo() (map[string]any, error) {
	account, err := at.executionVenue().AccountSnapshot(context.Background())
	if err != nil {
		return nil, fmt.Errorf("failed to get balance: %w", err)
	}
	positions, err := at.executionVenue().Positions(context.Background())
	if err != nil {
		return nil, fmt.Errorf("failed to get positions: %w", err)
	}
	totalEquity := account.TotalEquity.InexactFloat64()
	totalWalletBalance := account.WalletBalance.InexactFloat64()
	totalUnrealizedProfit := account.UnrealizedPnL.InexactFloat64()
	availableBalance := account.AvailableBalance.InexactFloat64()
	totalMarginUsed := 0.0
	totalUnrealizedPnLCalculated := 0.0
	for _, pos := range positions {
		quantity := pos.Quantity.Decimal().InexactFloat64()
		markPrice := pos.MarkPrice.Decimal().InexactFloat64()
		totalUnrealizedPnLCalculated += pos.UnrealizedPnL.Amount().InexactFloat64()
		leverage := pos.Leverage
		if leverage <= 0 {
			leverage = 10
		}
		marginUsed := pos.MarginUsed.Amount().InexactFloat64()
		if marginUsed <= 0 {
			marginUsed = (quantity * markPrice) / float64(leverage)
		}
		totalMarginUsed += marginUsed
	}
	diff := math.Abs(totalUnrealizedProfit - totalUnrealizedPnLCalculated)
	if diff > 5.0 {
		logger.Infof("⚠️ Unrealized P&L inconsistency: API=%.4f, Calculated=%.4f, Diff=%.4f", totalUnrealizedProfit, totalUnrealizedPnLCalculated, diff)
	}
	totalPnL := totalEquity - at.initialBalance
	totalPnLPct := 0.0
	if at.initialBalance > 0 {
		totalPnLPct = (totalPnL / at.initialBalance) * 100
	} else {
		logger.Infof("⚠️ Initial Balance abnormal: %.2f, cannot calculate P&L percentage", at.initialBalance)
	}
	marginUsedPct := 0.0
	if totalEquity > 0 {
		marginUsedPct = (totalMarginUsed / totalEquity) * 100
	}
	return map[string]any{
		"total_equity": totalEquity, "wallet_balance": totalWalletBalance,
		"unrealized_profit": totalUnrealizedProfit, "available_balance": availableBalance,
		"total_pnl": totalPnL, "total_pnl_pct": totalPnLPct, "initial_balance": at.initialBalance,
		"daily_pnl": at.dailyPnL, "position_count": len(positions),
		"margin_used": totalMarginUsed, "margin_used_pct": marginUsedPct,
	}, nil
}

// GetPositions 获取仓位列表（供 API）
func (at *AutoTrader) GetPositions() ([]map[string]any, error) {
	positions, err := at.executionVenue().Positions(context.Background())
	if err != nil {
		return nil, fmt.Errorf("failed to get positions: %w", err)
	}
	result := make([]map[string]any, 0, len(positions))
	for _, pos := range positions {
		quantity := pos.Quantity.Decimal().InexactFloat64()
		markPrice := pos.MarkPrice.Decimal().InexactFloat64()
		leverage := pos.Leverage
		if leverage <= 0 {
			leverage = 10
		}
		marginUsed := pos.MarginUsed.Amount().InexactFloat64()
		if marginUsed <= 0 {
			marginUsed = (quantity * markPrice) / float64(leverage)
		}
		unrealizedPnl := pos.UnrealizedPnL.Amount().InexactFloat64()
		result = append(result, map[string]any{
			"symbol": pos.Instrument.Symbol, "side": pos.Side.String(),
			"entry_price": pos.EntryPrice.Decimal().InexactFloat64(), "mark_price": markPrice,
			"quantity": quantity, "leverage": leverage, "unrealized_pnl": unrealizedPnl,
			"unrealized_pnl_pct": calculatePnLPercentage(unrealizedPnl, marginUsed),
			"liquidation_price":  pos.LiquidationPrice.Decimal().InexactFloat64(), "margin_used": marginUsed,
		})
	}
	return result, nil
}

// recordAndConfirmOrder 轮询订单状态以获取实际成交数据并记录仓位
// action 取值：open_long、open_short、close_long、close_short
// entryPrice：平仓时的入场价（开仓时为 0）
func (at *AutoTrader) recordAndConfirmOrder(orderResult map[string]any, symbol, action string, quantity float64, price float64, leverage int, entryPrice float64) {
	if at.store == nil {
		return
	}

	// 获取订单 ID（支持多种类型）
	var orderID string
	switch v := orderResult["orderId"].(type) {
	case int64:
		orderID = fmt.Sprintf("%d", v)
	case float64:
		orderID = fmt.Sprintf("%.0f", v)
	case string:
		orderID = v
	default:
		orderID = fmt.Sprintf("%v", v)
	}

	if orderID == "" || orderID == "0" {
		logger.Infof("  ⚠️ Order ID is empty, skipping record")
		return
	}

	// 确定 positionSide
	var positionSide string
	switch action {
	case "open_long", "close_long":
		positionSide = "LONG"
	case "open_short", "close_short":
		positionSide = "SHORT"
	}

	var actualPrice = price
	var actualQty = quantity
	var fee float64

	// 支持 OrderSync 的交易所：跳过即时订单记录，交给 OrderSync 处理
	// 这可确保 GetTrades API 数据准确并避免重复记录
	switch at.exchange {
	case "binance", "lighter", "hyperliquid", "bybit", "okx", "bitget", "aster", "kucoin", "gate":
		logger.Infof("  📝 Order submitted (id: %s), will be synced by OrderSync", orderID)
		return
	}

	// 对没有 OrderSync 的交易所（例如 Binance）：立即记录并轮询成交数据
	orderRecord := at.createOrderRecord(orderID, symbol, action, positionSide, quantity, price, leverage)
	if err := at.store.Order().CreateOrder(orderRecord); err != nil {
		logger.Infof("  ⚠️ Failed to record order: %v", err)
	} else {
		logger.Infof("  📝 Order recorded: %s [%s] %s", orderID, action, symbol)
	}

	// 等待订单成交并获取实际成交数据
	time.Sleep(500 * time.Millisecond)
	for range 5 {
		status, err := at.trader.GetOrderStatus(symbol, orderID)
		if err == nil {
			statusStr, _ := status["status"].(string)
			if statusStr == "FILLED" {
				// 获取实际成交价
				if avgPrice, ok := status["avgPrice"].(float64); ok && avgPrice > 0 {
					actualPrice = avgPrice
				}
				// 获取实际成交数量
				if execQty, ok := status["executedQty"].(float64); ok && execQty > 0 {
					actualQty = execQty
				}
				// 获取手续费
				if commission, ok := status["commission"].(float64); ok {
					fee = commission
				}
				logger.Infof("  ✅ Order filled: avgPrice=%.6f, qty=%.6f, fee=%.6f", actualPrice, actualQty, fee)

				// 将订单状态更新为 FILLED
				if err := at.store.Order().UpdateOrderStatus(orderRecord.ID, "FILLED", actualQty, actualPrice, fee); err != nil {
					logger.Infof("  ⚠️ Failed to update order status: %v", err)
				}

				// 记录成交详情
				at.recordOrderFill(orderRecord.ID, orderID, symbol, action, actualPrice, actualQty, fee)
				break
			} else if statusStr == "CANCELED" || statusStr == "EXPIRED" || statusStr == "REJECTED" {
				logger.Infof("  ⚠️ Order %s, skipping position record", statusStr)
				// 更新订单状态
				if err := at.store.Order().UpdateOrderStatus(orderRecord.ID, statusStr, 0, 0, 0); err != nil {
					logger.Infof("  ⚠️ Failed to update order status: %v", err)
				}
				return
			}
		}
		time.Sleep(500 * time.Millisecond)
	}

	// 规范化 symbol 以保持仓位记录一致
	normalizedSymbolForPosition := market.Normalize(symbol)

	logger.Infof("  📝 Recording position (ID: %s, action: %s, price: %.6f, qty: %.6f, fee: %.4f)",
		orderID, action, actualPrice, actualQty, fee)

	// 使用实际成交数据记录仓位变化（使用规范化 symbol）
	at.recordPositionChange(orderID, normalizedSymbolForPosition, positionSide, action, actualQty, actualPrice, leverage, entryPrice, fee)

	// 发送匿名交易统计以改进体验（异步、非阻塞）
	// 帮助我们了解所有部署中的产品整体使用情况
	telemetry.TrackTrade(telemetry.TradeEvent{
		Exchange:  at.exchange,
		TradeType: action,
		Symbol:    symbol,
		AmountUSD: actualPrice * actualQty,
		Leverage:  leverage,
		UserID:    at.userID,
		TraderID:  at.id,
	})
}

// recordPositionChange 记录仓位变化（开仓时创建记录，平仓时更新记录）
func (at *AutoTrader) recordPositionChange(orderID, symbol, side, action string, quantity, price float64, leverage int, entryPrice float64, fee float64) {
	if at.store == nil {
		return
	}

	switch action {
	case "open_long", "open_short":
		// 开仓：创建新的仓位记录
		nowMs := time.Now().UTC().UnixMilli()
		pos := &store.TraderPosition{
			TraderID:     at.id,
			ExchangeID:   at.exchangeID, // 交易所账户 UUID
			ExchangeType: at.exchange,   // 交易所类型：binance/bybit/okx 等
			Symbol:       symbol,
			Side:         side, // LONG 或 SHORT
			Quantity:     quantity,
			EntryPrice:   price,
			EntryOrderID: orderID,
			EntryTime:    nowMs,
			Leverage:     leverage,
			Status:       "OPEN",
			CreatedAt:    nowMs,
			UpdatedAt:    nowMs,
		}
		if err := at.store.Position().Create(pos); err != nil {
			logger.Infof("  ⚠️ Failed to record position: %v", err)
		} else {
			logger.Infof("  📊 Position recorded [%s] %s %s @ %.4f", at.id[:8], symbol, side, price)
		}

	case "close_long", "close_short":
		// 使用 PositionBuilder 平仓以保持处理一致
		// PositionBuilder 会处理两种情况：
		// 1. 如果存在未平仓仓位：正确平仓
		// 2. 如果没有未平仓仓位（例如表被清空）：创建已平仓记录
		posBuilder := store.NewPositionBuilder(at.store.Position())
		if err := posBuilder.ProcessTrade(
			at.id, at.exchangeID, at.exchange,
			symbol, side, action,
			quantity, price, fee, 0, // 将计算 realizedPnL
			time.Now().UTC().UnixMilli(), orderID,
		); err != nil {
			logger.Infof("  ⚠️ Failed to process close position: %v", err)
		} else {
			logger.Infof("  ✅ Position closed [%s] %s %s @ %.4f", at.id[:8], symbol, side, price)
		}
	}
}

// createOrderRecord 根据订单详情创建订单记录结构体
func (at *AutoTrader) createOrderRecord(orderID, symbol, action, positionSide string, quantity, price float64, leverage int) *store.TraderOrder {
	// 确定订单类型（自动交易员使用市价单）
	orderType := "MARKET"

	// 确定买卖方向（BUY/SELL）
	var side string
	switch action {
	case "open_long", "close_short":
		side = "BUY"
	case "open_short", "close_long":
		side = "SELL"
	}

	// 直接使用 action 作为 orderAction（保留小写格式）
	orderAction := action

	// 确定是否为只减仓订单
	reduceOnly := (action == "close_long" || action == "close_short")

	// 规范化交易符号以保持一致性
	normalizedSymbol := market.Normalize(symbol)

	return &store.TraderOrder{
		TraderID:        at.id,
		ExchangeID:      at.exchangeID,
		ExchangeType:    at.exchange,
		ExchangeOrderID: orderID,
		Symbol:          normalizedSymbol,
		Side:            side,
		PositionSide:    positionSide,
		Type:            orderType,
		TimeInForce:     "GTC",
		Quantity:        quantity,
		Price:           price,
		Status:          "NEW",
		FilledQuantity:  0,
		AvgFillPrice:    0,
		Commission:      0,
		CommissionAsset: "USDT",
		Leverage:        leverage,
		ReduceOnly:      reduceOnly,
		ClosePosition:   reduceOnly,
		OrderAction:     orderAction,
		CreatedAt:       time.Now().UTC().UnixMilli(),
		UpdatedAt:       time.Now().UTC().UnixMilli(),
	}
}

// recordOrderFill 记录订单成交/交易详情
func (at *AutoTrader) recordOrderFill(orderRecordID int64, exchangeOrderID, symbol, action string, price, quantity, fee float64) {
	if at.store == nil {
		return
	}

	// 确定买卖方向（BUY/SELL）
	var side string
	switch action {
	case "open_long", "close_short":
		side = "BUY"
	case "open_short", "close_long":
		side = "SELL"
	}

	// 生成简单成交 ID（交易所并不总提供）
	tradeID := fmt.Sprintf("%s-%d", exchangeOrderID, time.Now().UnixNano())

	// 规范化交易符号以保持一致性
	normalizedSymbol := market.Normalize(symbol)

	fill := &store.TraderFill{
		TraderID:        at.id,
		ExchangeID:      at.exchangeID,
		ExchangeType:    at.exchange,
		OrderID:         orderRecordID,
		ExchangeOrderID: exchangeOrderID,
		ExchangeTradeID: tradeID,
		Symbol:          normalizedSymbol,
		Side:            side,
		Price:           price,
		Quantity:        quantity,
		QuoteQuantity:   price * quantity,
		Commission:      fee,
		CommissionAsset: "USDT",
		RealizedPnL:     0,     // 平仓订单将进行计算
		IsMaker:         false, // 市价单通常为 taker
		CreatedAt:       time.Now().UTC().UnixMilli(),
	}

	// 计算平仓订单的已实现 PnL
	if action == "close_long" || action == "close_short" {
		// 尝试从当前持仓获取入场价
		var positionSide string
		if action == "close_long" {
			positionSide = "LONG"
		} else {
			positionSide = "SHORT"
		}

		if openPos, err := at.store.Position().GetOpenPositionBySymbol(at.id, symbol, positionSide); err == nil && openPos != nil {
			if positionSide == "LONG" {
				fill.RealizedPnL = (price - openPos.EntryPrice) * quantity
			} else {
				fill.RealizedPnL = (openPos.EntryPrice - price) * quantity
			}
		}
	}

	if err := at.store.Order().CreateFill(fill); err != nil {
		logger.Infof("  ⚠️ Failed to record fill: %v", err)
	} else {
		logger.Infof("  📋 Fill recorded: %.4f @ %.6f, fee: %.4f", quantity, price, fee)
	}
}

// GetOpenOrders 从交易所返回挂单（待触发 SL/TP）
func (at *AutoTrader) GetOpenOrders(symbol string) ([]OpenOrder, error) {
	return at.trader.GetOpenOrders(symbol)
}
