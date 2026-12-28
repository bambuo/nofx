package trader

import (
	"context"
	"fmt"
	"math"
	tradingdomain "nofx/domain/trading"
	"nofx/kernel"
	"nofx/logger"
	"nofx/market"
	"nofx/store"
	"nofx/trader/types"
	"strings"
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
		logger.Infof("⚠️ 保存净值快照失败：%v", err)
		return
	}
	if observer := at.observerOrNil(); observer != nil {
		observer.EmitEquity(snapshot.TraderID)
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
	if !record.CycleStartedAt.IsZero() {
		record.CycleDurationMs = time.Since(record.CycleStartedAt).Milliseconds()
	}

	if err := at.store.Decision().LogDecision(record); err != nil {
		logger.Infof("⚠️ 保存决策记录失败：%v", err)
		return err
	}

	if observer := at.observerOrNil(); observer != nil {
		observer.RecordCycle(record.TraderID, at.name, record.CycleStartedAt, record.CycleDurationMs, record.Success)
		observer.EmitDecisions(record.TraderID)
	}
	logger.Infof("📝 决策记录已保存：trader=%s，cycle=%d", at.id, at.cycleNumber)
	return nil
}

// marketStaleFactor 是行情陈旧判定倍数：最新 K 线距今超过主周期该倍数即视为陈旧。
const marketStaleFactor = 2

// collectRuntimeHealthMetrics 采集周期末的运行健康指标：
// 行情新鲜度、保护覆盖数量与未完结订单年龄。
func (at *AutoTrader) collectRuntimeHealthMetrics(tradeCtx *kernel.Context) {
	observer := at.observerOrNil()
	if observer == nil {
		return
	}

	// 行情新鲜度：取所有已取回行情中最旧的一路作为代表。
	if tradeCtx != nil && len(tradeCtx.MarketDataMap) > 0 {
		now := time.Now().UTC()
		var oldest time.Duration
		for _, d := range tradeCtx.MarketDataMap {
			if d == nil {
				continue
			}
			if age := d.Age(now); age > oldest {
				oldest = age
			}
		}
		stale := false
		if threshold := at.marketStaleThreshold(); threshold > 0 && oldest > threshold {
			stale = true
			at.logWarnf("⚠️ 行情陈旧：最旧行情距今 %v（阈值 %v）", oldest.Round(time.Second), threshold)
		}
		observer.SetMarketDataAge(at.id, oldest.Milliseconds(), stale)
	}

	// 保护覆盖：仅统计本进程内跟踪到的仓位。
	protected, tracked := at.protectionCoverage()
	unprotected := 0
	if tradeCtx != nil {
		unprotected = tradeCtx.Account.PositionCount - protected
		if unprotected < 0 {
			unprotected = 0
		}
	}
	observer.SetProtectionCoverage(at.id, tracked, protected, unprotected)

	// 未完结订单：数量与最老订单年龄。
	if at.store != nil {
		summary, err := at.store.Order().GetOpenOrderSummary(at.id)
		if err != nil {
			at.logWarnf("⚠️ 统计未完结订单失败：%v", err)
		} else {
			observer.SetOpenOrders(at.id, summary.Count, summary.OldestAgeMs)
		}
	}
}

// marketStaleThreshold 返回行情陈旧阈值（主周期时长的两倍）。
func (at *AutoTrader) marketStaleThreshold() time.Duration {
	if at.strategyEngine == nil {
		return 0
	}
	cfg := at.strategyEngine.GetConfig()
	if cfg == nil {
		return 0
	}
	tf := cfg.Indicators.Klines.PrimaryTimeframe
	if tf == "" {
		return 0
	}
	dur, err := market.TFDuration(tf)
	if err != nil {
		return 0
	}
	return dur * marketStaleFactor
}

// GetStatus 获取系统状态（供 API）。
func (at *AutoTrader) GetStatus() TraderStatus {
	aiProvider := "DeepSeek"
	if at.config.UseQwen {
		aiProvider = "Qwen"
	}

	at.isRunningMutex.RLock()
	isRunning := at.isRunning
	at.isRunningMutex.RUnlock()

	result := TraderStatus{
		TraderID:       at.id,
		TraderName:     at.name,
		AIModel:        at.aiModel,
		Exchange:       at.exchange,
		IsRunning:      isRunning,
		StartTime:      at.startTime.Format(time.RFC3339),
		RuntimeMinutes: int(time.Since(at.startTime).Minutes()),
		CallCount:      at.callCount,
		InitialBalance: at.initialBalance,
		ScanInterval:   at.config.ScanInterval.String(),
		StopUntil:      at.stopUntil.Format(time.RFC3339),
		LastResetTime:  at.lastResetTime.Format(time.RFC3339),
		AIProvider:     aiProvider,
	}

	// 添加策略信息
	if at.config.StrategyConfig != nil {
		result.StrategyType = at.config.StrategyConfig.StrategyType
		if at.config.StrategyConfig.GridConfig != nil {
			result.GridSymbol = at.config.StrategyConfig.GridConfig.Symbol
		}
	}

	return result
}

// GetAccountInfo 获取账户信息（供 API）
func (at *AutoTrader) GetAccountInfo() (AccountInfo, error) {
	return at.GetAccountInfoContext(context.Background())
}

func (at *AutoTrader) GetAccountInfoContext(ctx context.Context) (AccountInfo, error) {
	account, err := at.executionVenue().AccountSnapshot(ctx)
	if err != nil {
		return AccountInfo{}, fmt.Errorf("failed to get balance: %w", err)
	}
	positions, err := at.executionVenue().Positions(ctx)
	if err != nil {
		return AccountInfo{}, fmt.Errorf("failed to get positions: %w", err)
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
		logger.Infof("⚠️ 未实现盈亏不一致：API=%.4f，计算值=%.4f，差值=%.4f", totalUnrealizedProfit, totalUnrealizedPnLCalculated, diff)
	}
	totalPnL := totalEquity - at.initialBalance
	totalPnLPct := 0.0
	if at.initialBalance > 0 {
		totalPnLPct = (totalPnL / at.initialBalance) * 100
	} else {
		logger.Infof("⚠️ 初始余额异常：%.2f，无法计算盈亏百分比", at.initialBalance)
	}
	marginUsedPct := 0.0
	if totalEquity > 0 {
		marginUsedPct = (totalMarginUsed / totalEquity) * 100
	}
	return AccountInfo{
		TotalEquity: totalEquity, WalletBalance: totalWalletBalance,
		UnrealizedProfit: totalUnrealizedProfit, AvailableBalance: availableBalance,
		TotalPnL: totalPnL, TotalPnLPct: totalPnLPct, InitialBalance: at.initialBalance,
		DailyPnL: at.dailyPnL, PositionCount: len(positions),
		MarginUsed: totalMarginUsed, MarginUsedPct: marginUsedPct,
	}, nil
}

// GetPositions 获取仓位列表（供 API）。
func (at *AutoTrader) GetPositions() ([]PositionInfo, error) {
	return at.GetPositionsContext(context.Background())
}

func (at *AutoTrader) GetPositionsContext(ctx context.Context) ([]PositionInfo, error) {
	positions, err := at.executionVenue().Positions(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get positions: %w", err)
	}
	result := make([]PositionInfo, 0, len(positions))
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
		result = append(result, PositionInfo{
			Symbol: pos.Instrument.Symbol, Side: pos.Side.String(),
			EntryPrice: pos.EntryPrice.Decimal().InexactFloat64(), MarkPrice: markPrice,
			Quantity: quantity, Leverage: leverage, UnrealizedPnL: unrealizedPnl,
			UnrealizedPnLPct: calculatePnLPercentage(unrealizedPnl, marginUsed),
			LiquidationPrice: pos.LiquidationPrice.Decimal().InexactFloat64(), MarginUsed: marginUsed,
		})
	}
	return result, nil
}

// recordAndConfirmReportContext 使用规范订单回执轮询成交并记录仓位。
// action 取值：open_long、open_short、close_long、close_short
// entryPrice：平仓时的入场价（开仓时为 0）
func (at *AutoTrader) recordAndConfirmReportContext(ctx context.Context, report tradingdomain.OrderReport, symbol, action string, quantity float64, price float64, leverage int, entryPrice float64) {
	if at.store == nil {
		return
	}

	orderID := strings.TrimSpace(report.VenueOrderID)
	if orderID == "" && report.ClientOrderIndex > 0 {
		orderID = fmt.Sprintf("%d", report.ClientOrderIndex)
	}

	if orderID == "" || orderID == "0" {
		logger.Infof("  ⚠️ 订单 ID 为空，跳过记录")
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
		logger.Infof("  📝 订单已提交（id：%s），将由 OrderSync 同步", orderID)
		return
	}

	// 对没有 OrderSync 的交易所立即记录并轮询成交数据。
	orderRecord := at.createOrderRecord(orderID, symbol, action, positionSide, quantity, price, leverage)
	orderRecord.ClientOrderID = report.ClientOrderID.String()
	if err := at.store.Order().CreateOrder(orderRecord); err != nil {
		logger.Infof("  ⚠️ 记录订单失败：%v", err)
	} else {
		logger.Infof("  📝 订单已记录：%s [%s] %s", orderID, action, symbol)
	}

	current := report
	if current.State == "" {
		current.State = tradingdomain.OrderUnknown
	}
	if !current.IsTerminal() {
		if err := sleepWithTraderContext(ctx, 500*time.Millisecond); err != nil {
			return
		}
		instrument, instrumentErr := tradingdomain.NewInstrumentID(at.executionVenueName(), symbol)
		reference := tradingdomain.OrderReferenceFromReport(report)
		if reference.Validate() != nil && orderID != "" {
			reference = tradingdomain.OrderReference{VenueOrderID: orderID}
		}
		for attempt := 0; attempt < 5 && instrumentErr == nil && reference.Validate() == nil; attempt++ {
			next, err := at.executionVenue().ResolveOrder(ctx, instrument, reference)
			if err == nil {
				merged, mergeErr := tradingdomain.ApplyOrderReport(current, next)
				if mergeErr == nil {
					current = merged
					_ = at.store.Order().UpdateOrderStatus(orderRecord.ID, current.State.String(), current.FilledQuantity.Decimal().InexactFloat64(), current.AverageFillPrice.Decimal().InexactFloat64(), current.Commission.InexactFloat64())
					if current.IsTerminal() {
						break
					}
				}
			}
			if err := sleepWithTraderContext(ctx, 500*time.Millisecond); err != nil {
				return
			}
		}
	}
	if current.State == tradingdomain.OrderFilled {
		if current.AverageFillPrice.IsPositive() {
			actualPrice = current.AverageFillPrice.Decimal().InexactFloat64()
		}
		if current.FilledQuantity.Decimal().IsPositive() {
			actualQty = current.FilledQuantity.Decimal().InexactFloat64()
		}
		fee = current.Commission.InexactFloat64()
		logger.Infof("  ✅ 订单已成交：avgPrice=%.6f，qty=%.6f，fee=%.6f", actualPrice, actualQty, fee)
		if err := at.store.Order().UpdateOrderStatus(orderRecord.ID, tradingdomain.OrderFilled.String(), actualQty, actualPrice, fee); err != nil {
			logger.Infof("  ⚠️ 更新订单状态失败：%v", err)
		}
		at.recordOrderFill(orderRecord.ID, orderID, symbol, action, actualPrice, actualQty, fee)
	} else if current.IsTerminal() {
		logger.Infof("  ⚠️ 订单 %s，跳过仓位记录", current.State)
		if err := at.store.Order().UpdateOrderStatus(orderRecord.ID, current.State.String(), current.FilledQuantity.Decimal().InexactFloat64(), current.AverageFillPrice.Decimal().InexactFloat64(), current.Commission.InexactFloat64()); err != nil {
			logger.Infof("  ⚠️ 更新订单状态失败：%v", err)
		}
		return
	}

	// 规范化 symbol 以保持仓位记录一致
	normalizedSymbolForPosition := market.Normalize(symbol)

	logger.Infof("  📝 正在记录仓位（ID：%s，action：%s，price：%.6f，qty：%.6f，fee：%.4f）",
		orderID, action, actualPrice, actualQty, fee)

	// 使用实际成交数据记录仓位变化（使用规范化 symbol）
	at.recordPositionChange(orderID, normalizedSymbolForPosition, positionSide, action, actualQty, actualPrice, leverage, entryPrice, fee)

	// 发送匿名交易统计以改进体验（异步、非阻塞）
	// 帮助我们了解所有部署中的产品整体使用情况
	if observer := at.observerOrNil(); observer != nil {
		observer.TrackTrade(types.TradeTelemetry{
			Exchange:  at.exchange,
			TradeType: action,
			Symbol:    symbol,
			AmountUSD: actualPrice * actualQty,
			Leverage:  leverage,
			UserID:    at.userID,
			TraderID:  at.id,
		})
	}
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
			logger.Infof("  ⚠️ 记录仓位失败：%v", err)
		} else {
			logger.Infof("  📊 仓位已记录 [%s] %s %s @ %.4f", at.id[:8], symbol, side, price)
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
			logger.Infof("  ⚠️ 处理平仓失败：%v", err)
		} else {
			logger.Infof("  ✅ 仓位已平 [%s] %s %s @ %.4f", at.id[:8], symbol, side, price)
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
		logger.Infof("  ⚠️ 记录成交失败：%v", err)
	} else {
		logger.Infof("  📋 成交已记录：%.4f @ %.6f，fee：%.4f", quantity, price, fee)
	}
}

// GetOpenOrders 从交易所返回挂单（待触发 SL/TP）
func (at *AutoTrader) GetOpenOrders(symbol string) ([]OpenOrder, error) {
	return at.GetOpenOrdersContext(context.Background(), symbol)
}

func (at *AutoTrader) GetOpenOrdersContext(ctx context.Context, symbol string) ([]OpenOrder, error) {
	instrument, err := tradingdomain.NewInstrumentID(at.executionVenueName(), symbol)
	if err != nil {
		return nil, err
	}
	orders, err := at.executionVenue().OpenOrders(ctx, instrument)
	if err != nil {
		return nil, err
	}
	result := make([]OpenOrder, 0, len(orders))
	for _, order := range orders {
		result = append(result, OpenOrder{
			OrderID: order.OrderID, Symbol: symbol, Side: order.Side.String(), PositionSide: strings.ToUpper(order.PositionSide.String()),
			Type: order.Type.String(), Price: order.Price.Decimal().InexactFloat64(), StopPrice: order.TriggerPrice.Decimal().InexactFloat64(),
			Quantity: order.Quantity.Decimal().InexactFloat64(), Status: order.State.String(),
		})
	}
	return result, nil
}
