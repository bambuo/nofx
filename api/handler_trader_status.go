package api

import (
	"errors"
	"net/http"

	"nofx/logger"
	"nofx/service"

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

// handleClosePosition 一键平仓（用例编排由 service.PositionCloseService 承载）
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

	outcome, err := s.positionClose.ClosePosition(c.Request.Context(), userID, traderID, req.Symbol, req.Side)
	if err != nil {
		var closeErr *service.ClosePositionError
		if errors.As(err, &closeErr) {
			switch closeErr.Kind {
			case service.ClosePositionNotFound:
				c.JSON(http.StatusNotFound, gin.H{"error": closeErr.Message})
			case service.ClosePositionBadRequest:
				SafeBadRequest(c, closeErr.Message)
			default:
				SafeInternalError(c, closeErr.Operation, closeErr.Err)
			}
			return
		}
		SafeInternalError(c, "Close position", err)
		return
	}

	if outcome.Spot != nil {
		c.JSON(http.StatusOK, gin.H{
			"message":    "Spot sell order submitted",
			"orderId":    outcome.Spot.OrderID,
			"status":     outcome.Spot.Status,
			"quantity":   outcome.Spot.Quantity,
			"limitPrice": outcome.Spot.LimitPrice,
			"result":     outcome.Spot.Report,
		})
		return
	}
	if outcome.Position != nil {
		c.JSON(http.StatusOK, gin.H{
			"message": "Position closed successfully",
			"symbol":  outcome.Position.Symbol,
			"side":    outcome.Position.Side,
			"result": gin.H{
				"orderId":     outcome.Position.OrderID,
				"status":      outcome.Position.Status,
				"executedQty": outcome.Position.ExecutedQty,
				"avgPrice":    outcome.Position.AvgPrice,
			},
		})
		return
	}
	SafeInternalError(c, "Close position", errors.New("empty close position outcome"))
}
