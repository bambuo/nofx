package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	tradingdomain "nofx/domain/trading"
	"nofx/logger"
	"nofx/market"
	"nofx/service"
	"nofx/store"
	"nofx/trader"

	"github.com/gin-gonic/gin"
)

// handleGetGridRiskInfo 返回网格交易员当前的风险信息
func (s *Server) handleGetGridRiskInfo(c *gin.Context) {
	traderID := c.Param("id")

	autoTrader, err := s.traderManager.GetTrader(traderID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "trader not found"})
		return
	}

	riskInfo := autoTrader.GetGridRiskInfo()
	c.JSON(http.StatusOK, riskInfo)
}

// handleSyncBalance 将交易所余额同步到 initial_balance（方案 B：手动同步 + 方案 C：智能检测）
func (s *Server) handleSyncBalance(c *gin.Context) {
	userID := c.GetString("user_id")
	traderID := c.Param("id")

	logger.Infof("🔄 用户 %s 请求同步交易员 %s 的余额", userID, traderID)

	// 从数据库获取交易员配置（包括交易所信息）
	fullConfig, err := s.store.Trader().GetFullConfig(userID, traderID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Trader does not exist"})
		return
	}

	traderConfig := fullConfig.Trader
	exchangeCfg := fullConfig.Exchange

	if exchangeCfg == nil || !exchangeCfg.Enabled {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Exchange not configured or not enabled"})
		return
	}

	tempTrader, createErr := service.BuildExchangeProbeTrader(exchangeCfg, userID)
	if createErr != nil {
		logger.Infof("⚠️ 创建临时交易员失败：%v", createErr)
		SafeInternalError(c, "Failed to connect to exchange", createErr)
		return
	}

	// 查询实际余额
	account, balanceErr := tempTrader.AccountSnapshot(c.Request.Context())
	if balanceErr != nil {
		logger.Infof("⚠️ 查询交易所余额失败：%v", balanceErr)
		SafeInternalError(c, "Failed to query balance", balanceErr)
		return
	}

	// 提取总净值（计算盈亏需要账户总价值，而非可用余额）
	actualBalance := account.TotalEquity.InexactFloat64()
	if actualBalance <= 0 {
		actualBalance = account.WalletBalance.InexactFloat64() + account.UnrealizedPnL.InexactFloat64()
	}
	if actualBalance <= 0 {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Unable to get total equity"})
		return
	}

	s.exchangeAccountStates.Invalidate(userID)

	oldBalance := traderConfig.InitialBalance

	// 智能余额变化检测
	changePercent := ((actualBalance - oldBalance) / oldBalance) * 100
	changeType := "increase"
	if changePercent < 0 {
		changeType = "decrease"
	}

	logger.Infof("✓ 已查询到交易所实际余额：%.2f USDT（当前配置：%.2f USDT，变化：%.2f%%）",
		actualBalance, oldBalance, changePercent)

	// 更新数据库中的 initial_balance
	err = s.store.Trader().UpdateInitialBalance(userID, traderID, actualBalance)
	if err != nil {
		logger.Infof("❌ 更新 initial_balance 失败：%v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update balance"})
		return
	}

	// 将交易员重新加载到内存
	err = s.traderManager.LoadUserTradersFromStore(s.store, userID)
	if err != nil {
		logger.Infof("⚠️ 重新加载用户交易员到内存失败：%v", err)
	}

	logger.Infof("✅ 已同步余额：%.2f → %.2f USDT（%s %.2f%%）", oldBalance, actualBalance, changeType, changePercent)

	c.JSON(http.StatusOK, gin.H{
		"message":        "Balance synced successfully",
		"old_balance":    oldBalance,
		"new_balance":    actualBalance,
		"change_percent": changePercent,
		"change_type":    changeType,
	})
}

// handleClosePosition 一键平仓
func (s *Server) handleClosePosition(c *gin.Context) {
	userID := c.GetString("user_id")
	traderID := c.Param("id")

	var req struct {
		Symbol string `json:"symbol" binding:"required"`
		Side   string `json:"side" binding:"required"` // "LONG" 或 "SHORT"
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Parameter error: symbol and side are required"})
		return
	}

	logger.Infof("🔻 用户 %s 请求平仓：trader=%s，symbol=%s，side=%s", userID, traderID, req.Symbol, req.Side)

	// 从数据库获取交易员配置（包括交易所信息）
	fullConfig, err := s.store.Trader().GetFullConfig(userID, traderID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Trader does not exist"})
		return
	}

	exchangeCfg := fullConfig.Exchange

	if exchangeCfg == nil || !exchangeCfg.Enabled {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Exchange not configured or not enabled"})
		return
	}

	// 交易所客户端只暴露类型化端口，控制接口不再解析原始 map。
	client, createErr := service.BuildExchangeProbeTrader(exchangeCfg, userID)
	if createErr != nil {
		logger.Infof("⚠️ 创建临时交易员失败：%v", createErr)
		SafeInternalError(c, "Failed to connect to exchange", createErr)
		return
	}

	requestCtx := c.Request.Context()
	requestedSide, sideErr := tradingdomain.ParsePositionSide(req.Side)
	if sideErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "side must be LONG or SHORT"})
		return
	}
	positions, err := client.Positions(requestCtx)
	if errors.Is(err, tradingdomain.ErrUnsupportedCapability) {
		s.handleSpotClose(c, client, traderID, exchangeCfg, req.Symbol, requestedSide)
		return
	}
	if err != nil {
		logger.Infof("⚠️ 获取仓位失败：%v", err)
	}

	var posQty float64
	var entryPrice float64
	for _, pos := range positions {
		if strings.EqualFold(market.Normalize(pos.Instrument.Symbol), market.Normalize(req.Symbol)) && pos.Side == requestedSide {
			posQty = pos.Quantity.Decimal().InexactFloat64()
			entryPrice = pos.EntryPrice.Decimal().InexactFloat64()
			break
		}
	}

	key := tradingdomain.DeriveIdempotencyKey("manual-close", traderID, req.Symbol, requestedSide.String(), fmt.Sprintf("%d", time.Now().UTC().UnixNano()))
	intent, intentErr := tradingdomain.NewMarketCloseIntent(exchangeCfg.ExchangeType, req.Symbol, key.String(), requestedSide, tradingdomain.ZeroQuantity())
	if intentErr != nil {
		SafeBadRequest(c, "Invalid close request")
		return
	}
	report, closeErr := client.SubmitOrder(requestCtx, intent)
	if closeErr != nil {
		logger.Infof("❌ 平仓失败：symbol=%s，side=%s，error=%v", req.Symbol, req.Side, closeErr)
		SafeInternalError(c, "Close position", closeErr)
		return
	}

	result := gin.H{
		"orderId": report.VenueOrderID, "status": report.State.String(),
		"executedQty": report.FilledQuantity.Decimal().InexactFloat64(),
		"avgPrice":    report.AverageFillPrice.Decimal().InexactFloat64(),
	}
	logger.Infof("✅ 平仓成功：symbol=%s，side=%s，qty=%.6f，result=%v", req.Symbol, req.Side, posQty, result)

	// 手动平仓可能发生在机器人停止期间，必须立即回填成交与仓位。
	if syncErr := s.syncOrdersAfterManualClose(requestCtx, client, traderID, exchangeCfg.ID, exchangeCfg.ExchangeType); syncErr != nil {
		logger.Infof("  ⚠️ 手动平仓同步失败：%v", syncErr)
		s.recordClosePositionOrder(traderID, exchangeCfg.ID, exchangeCfg.ExchangeType, req.Symbol, req.Side, posQty, entryPrice, report)
	}

	c.JSON(http.StatusOK, gin.H{
		"message": "Position closed successfully",
		"symbol":  req.Symbol,
		"side":    req.Side,
		"result":  result,
	})
}

func (s *Server) syncOrdersFromExchange(ctx context.Context, exchangeTrader *trader.ExchangeClient, traderID, exchangeID, exchangeType string) error {
	return exchangeTrader.SyncOrdersOnce(ctx, traderID, exchangeID, exchangeType, s.store)
}

func (s *Server) syncOrdersAfterManualClose(ctx context.Context, exchangeTrader *trader.ExchangeClient, traderID, exchangeID, exchangeType string) error {
	var lastErr error
	for attempt := 1; attempt <= 4; attempt++ {
		if attempt > 1 {
			timer := time.NewTimer(time.Duration(attempt-1) * 500 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
		if err := s.syncOrdersFromExchange(ctx, exchangeTrader, traderID, exchangeID, exchangeType); err != nil {
			lastErr = err
			continue
		}
		return nil
	}
	if lastErr != nil {
		return lastErr
	}
	return fmt.Errorf("manual close sync did not run")
}

// recordClosePositionOrder 将平仓订单记录到数据库（Lighter 版本 —— 直接使用 FILLED 状态）
func (s *Server) recordClosePositionOrder(traderID, exchangeID, exchangeType, symbol, side string, quantity, exitPrice float64, report tradingdomain.OrderReport) {
	// 对支持 OrderSync 的交易所跳过 —— 由后台同步处理，避免重复
	switch exchangeType {
	case "binance", "lighter", "hyperliquid", "bybit", "okx", "bitget", "aster", "gate":
		logger.Infof("  📝 平仓订单将由 OrderSync 同步，跳过即时记录")
		return
	}

	// NO_POSITION 不产生订单记录。
	if strings.EqualFold(report.Reason, "NO_POSITION") {
		logger.Infof("  ⚠️ 没有可平仓位，跳过订单记录")
		return
	}
	orderID := strings.TrimSpace(report.VenueOrderID)
	if report.FilledQuantity.Decimal().IsPositive() {
		quantity = report.FilledQuantity.Decimal().InexactFloat64()
	}
	if report.AverageFillPrice.IsPositive() {
		exitPrice = report.AverageFillPrice.Decimal().InexactFloat64()
	}

	if orderID == "" || orderID == "0" {
		logger.Infof("  ⚠️ 订单 ID 为空，跳过记录")
		return
	}

	// 根据 side 确定订单动作
	var orderAction string
	if side == "LONG" {
		orderAction = "close_long"
	} else {
		orderAction = "close_short"
	}

	// 如果没有平仓价，使用入场价
	if exitPrice == 0 {
		exitPrice = quantity * 100 // 如果没有价格则粗略估算
	}

	// 估算手续费（Lighter taker 为 0.04%）
	fee := exitPrice * quantity * 0.0004

	// 创建订单记录 —— 直接设为 FILLED（Lighter 市价单立即成交）
	orderRecord := &store.TraderOrder{
		TraderID:        traderID,
		ExchangeID:      exchangeID,
		ExchangeType:    exchangeType,
		ExchangeOrderID: orderID,
		Symbol:          symbol,
		PositionSide:    side,
		OrderAction:     orderAction,
		Type:            "MARKET",
		Side:            getSideFromAction(orderAction),
		Quantity:        quantity,
		Price:           0, // 市价单
		Status:          "FILLED",
		FilledQuantity:  quantity,
		AvgFillPrice:    exitPrice,
		Commission:      fee,
		FilledAt:        time.Now().UTC().UnixMilli(),
		CreatedAt:       time.Now().UTC().UnixMilli(),
		UpdatedAt:       time.Now().UTC().UnixMilli(),
	}

	if err := s.store.Order().CreateOrder(orderRecord); err != nil {
		logger.Infof("  ⚠️ 记录订单失败：%v", err)
		return
	}

	logger.Infof("  ✅ 订单已记录为 FILLED：%s [%s] %s qty=%.6f price=%.6f", orderID, orderAction, symbol, quantity, exitPrice)

	// 立即创建成交记录
	tradeID := fmt.Sprintf("%s-%d", orderID, time.Now().UnixNano())
	fillRecord := &store.TraderFill{
		TraderID:        traderID,
		ExchangeID:      exchangeID,
		ExchangeType:    exchangeType,
		OrderID:         orderRecord.ID,
		ExchangeOrderID: orderID,
		ExchangeTradeID: tradeID,
		Symbol:          symbol,
		Side:            getSideFromAction(orderAction),
		Price:           exitPrice,
		Quantity:        quantity,
		QuoteQuantity:   exitPrice * quantity,
		Commission:      fee,
		CommissionAsset: "USDT",
		RealizedPnL:     0,
		IsMaker:         false,
		CreatedAt:       time.Now().UTC().UnixMilli(),
	}

	if err := s.store.Order().CreateFill(fillRecord); err != nil {
		logger.Infof("  ⚠️ 记录成交失败：%v", err)
	} else {
		logger.Infof("  ✅ 已创建成交记录：price=%.6f qty=%.6f", exitPrice, quantity)
	}
}

// getSideFromAction 从订单动作获取买卖方向（BUY/SELL）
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

// handleSpotClose sells available spot holdings through the venue's spot role.
// It never creates or closes a leveraged position.
func (s *Server) handleSpotClose(c *gin.Context, client *trader.ExchangeClient, traderID string, exchangeCfg *store.Exchange, symbol string, side tradingdomain.PositionSide) {
	if side != tradingdomain.PositionLong {
		SafeBadRequest(c, "spot holdings cannot close a short position")
		return
	}
	requestCtx := c.Request.Context()
	balances, err := client.SpotBalances(requestCtx)
	if err != nil {
		SafeInternalError(c, "Read spot balances", err)
		return
	}
	instrument, err := tradingdomain.NewInstrumentID(exchangeCfg.ExchangeType, symbol)
	if err != nil {
		SafeBadRequest(c, "Invalid spot instrument")
		return
	}
	var available tradingdomain.Quantity
	for _, balance := range balances {
		if strings.EqualFold(string(balance.Asset)+"IDR", instrument.Symbol) {
			available = balance.Available
			break
		}
	}
	if available.IsZero() {
		SafeBadRequest(c, "No available spot balance to sell")
		return
	}
	price, err := client.MarketPrice(requestCtx, instrument)
	if err != nil {
		SafeInternalError(c, "Read spot market price", err)
		return
	}
	key := tradingdomain.DeriveIdempotencyKey("manual-spot-close", traderID, instrument.Symbol, fmt.Sprintf("%d", time.Now().UTC().UnixNano()))
	intent, err := tradingdomain.NewSpotLimitIntent(instrument.Venue, instrument.Symbol, key.String(), tradingdomain.OrderSell, available, price)
	if err != nil {
		SafeBadRequest(c, "Invalid spot sell request")
		return
	}
	report, err := client.SubmitSpotOrder(requestCtx, intent)
	if err != nil {
		logger.Infof("❌ 现货卖出失败：symbol=%s，error=%v", instrument.Symbol, err)
		SafeInternalError(c, "Close spot holding", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"message":    "Spot sell order submitted",
		"orderId":    report.VenueOrderID,
		"status":     report.State.String(),
		"quantity":   report.RequestedQuantity.String(),
		"limitPrice": report.LimitPrice.String(),
		"result":     report,
	})
}
