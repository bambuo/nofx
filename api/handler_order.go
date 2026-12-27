package api

import (
	"net/http"
	"strconv"

	"nofx/logger"
	"nofx/market"
	"nofx/service"

	"github.com/gin-gonic/gin"
)

// TraderListItem 是交易员列表条目。
type TraderListItem struct {
	TraderID          string  `json:"trader_id"`
	TraderName        string  `json:"trader_name"`
	AIModel           string  `json:"ai_model"`
	ExchangeID        string  `json:"exchange_id"`
	IsRunning         bool    `json:"is_running"`
	ShowInCompetition bool    `json:"show_in_competition"`
	InitialBalance    float64 `json:"initial_balance"`
	StrategyID        string  `json:"strategy_id"`
	StrategyName      string  `json:"strategy_name"`
}

// TraderConfigDetail 是交易员详细配置响应。
type TraderConfigDetail struct {
	TraderID            string  `json:"trader_id"`
	TraderName          string  `json:"trader_name"`
	AIModel             string  `json:"ai_model"`
	ExchangeID          string  `json:"exchange_id"`
	StrategyID          string  `json:"strategy_id"`
	InitialBalance      float64 `json:"initial_balance"`
	ScanIntervalMinutes int     `json:"scan_interval_minutes"`
	BTCETHLeverage      int     `json:"btc_eth_leverage"`
	AltcoinLeverage     int     `json:"altcoin_leverage"`
	TradingSymbols      string  `json:"trading_symbols"`
	CustomPrompt        string  `json:"custom_prompt"`
	OverrideBasePrompt  bool    `json:"override_base_prompt"`
	IsCrossMargin       bool    `json:"is_cross_margin"`
	UseAI500            bool    `json:"use_ai500"`
	UseOITop            bool    `json:"use_oit_top"`
	IsRunning           bool    `json:"is_running"`
}

// handleTraderList 交易员列表
func (s *Server) handleTraderList(c *gin.Context) {
	userID := c.GetString("user_id")
	traders, err := s.store.Trader().List(userID)
	if err != nil {
		SafeInternalError(c, "Failed to get trader list", err)
		return
	}

	result := make([]TraderListItem, 0, len(traders))
	for _, trader := range traders {
		// 获取实时运行状态
		isRunning := trader.IsRunning
		if at, err := s.traderManager.GetTrader(trader.ID); err == nil {
			isRunning = at.GetStatus().IsRunning
		}

		// 如果设置了 strategy_id 则获取策略名称
		var strategyName string
		if trader.StrategyID != "" {
			if strategy, err := s.store.Strategy().Get(userID, trader.StrategyID); err == nil {
				strategyName = strategy.Name
			}
		}

		// 返回完整 AIModelID（例如 "admin_deepseek"），不要截断
		// 前端需要完整 ID 验证模型存在（与 handleGetTraderConfig 一致）
		result = append(result, TraderListItem{
			TraderID: trader.ID, TraderName: trader.Name, AIModel: trader.AIModelID, ExchangeID: trader.ExchangeID,
			IsRunning: isRunning, ShowInCompetition: trader.ShowInCompetition, InitialBalance: trader.InitialBalance,
			StrategyID: trader.StrategyID, StrategyName: strategyName,
		})
	}

	c.JSON(http.StatusOK, result)
}

// handleGetTraderConfig 获取交易员详细配置
func (s *Server) handleGetTraderConfig(c *gin.Context) {
	userID := c.GetString("user_id")
	traderID := c.Param("id")

	if traderID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Trader ID cannot be empty"})
		return
	}

	fullCfg, err := s.store.Trader().GetFullConfig(userID, traderID)
	if err != nil {
		SafeNotFound(c, "Trader config")
		return
	}
	traderConfig := fullCfg.Trader

	// 获取实时运行状态
	isRunning := traderConfig.IsRunning
	if at, err := s.traderManager.GetTrader(traderID); err == nil {
		isRunning = at.GetStatus().IsRunning
	}

	// 原样返回完整模型 ID，与前端模型列表一致
	aiModelID := traderConfig.AIModelID

	result := TraderConfigDetail{
		TraderID: traderConfig.ID, TraderName: traderConfig.Name, AIModel: aiModelID,
		ExchangeID: traderConfig.ExchangeID, StrategyID: traderConfig.StrategyID,
		InitialBalance: traderConfig.InitialBalance, ScanIntervalMinutes: traderConfig.ScanIntervalMinutes,
		BTCETHLeverage: traderConfig.BTCETHLeverage, AltcoinLeverage: traderConfig.AltcoinLeverage,
		TradingSymbols: traderConfig.TradingSymbols, CustomPrompt: traderConfig.CustomPrompt,
		OverrideBasePrompt: traderConfig.OverrideBasePrompt, IsCrossMargin: traderConfig.IsCrossMargin,
		UseAI500: traderConfig.UseAI500, UseOITop: traderConfig.UseOITop, IsRunning: isRunning,
	}

	c.JSON(http.StatusOK, result)
}

// handleStatus 系统状态
func (s *Server) handleStatus(c *gin.Context) {
	_, traderID, err := s.getTraderFromQuery(c)
	if err != nil {
		SafeBadRequest(c, "Invalid trader ID")
		return
	}

	trader, err := s.traderManager.GetTrader(traderID)
	if err != nil {
		SafeNotFound(c, "Trader")
		return
	}

	status := trader.GetStatus()
	c.JSON(http.StatusOK, status)
}

// handleAccount 账户信息
func (s *Server) handleAccount(c *gin.Context) {
	_, traderID, err := s.getTraderFromQuery(c)
	if err != nil {
		SafeBadRequest(c, "Invalid trader ID")
		return
	}

	trader, err := s.traderManager.GetTrader(traderID)
	if err != nil {
		SafeNotFound(c, "Trader")
		return
	}

	logger.Infof("📊 收到账户信息请求 [%s]", trader.GetName())
	account, err := trader.GetAccountInfoContext(c.Request.Context())
	if err != nil {
		SafeInternalError(c, "Get account info", err)
		return
	}

	logger.Infof("✓ 返回账户信息 [%s]：equity=%.2f，available=%.2f，pnl=%.2f（%.2f%%）",
		trader.GetName(),
		account.TotalEquity,
		account.AvailableBalance,
		account.TotalPnL,
		account.TotalPnLPct)
	c.JSON(http.StatusOK, account)
}

// handlePositions 仓位列表
func (s *Server) handlePositions(c *gin.Context) {
	_, traderID, err := s.getTraderFromQuery(c)
	if err != nil {
		SafeBadRequest(c, "Invalid trader ID")
		return
	}

	trader, err := s.traderManager.GetTrader(traderID)
	if err != nil {
		SafeNotFound(c, "Trader")
		return
	}

	positions, err := trader.GetPositionsContext(c.Request.Context())
	if err != nil {
		SafeInternalError(c, "Get positions", err)
		return
	}

	c.JSON(http.StatusOK, positions)
}

// handlePositionHistory 带统计的已平仓历史
func (s *Server) handlePositionHistory(c *gin.Context) {
	_, traderID, err := s.getTraderFromQuery(c)
	if err != nil {
		SafeBadRequest(c, "Invalid trader ID")
		return
	}

	trader, err := s.traderManager.GetTrader(traderID)
	if err != nil {
		SafeNotFound(c, "Trader")
		return
	}

	// 获取可选查询参数
	limitStr := c.DefaultQuery("limit", "100")
	limit := 100
	if l, err := strconv.Atoi(limitStr); err == nil && l > 0 && l <= 500 {
		limit = l
	}

	// 获取存储
	store := trader.GetStore()
	if store == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Store not available"})
		return
	}

	userID := c.GetString("user_id")
	if fullCfg, cfgErr := s.store.Trader().GetFullConfig(userID, traderID); cfgErr == nil && fullCfg.Exchange != nil {
		if syncErr := service.SyncOrdersFromExchange(
			c.Request.Context(),
			trader.GetExchangeClient(),
			trader.GetID(),
			fullCfg.Exchange.ID,
			fullCfg.Exchange.ExchangeType,
			s.store,
		); syncErr != nil {
			logger.Infof("⚠️ 已跳过仓位历史刷新同步：%v", syncErr)
		}
	}

	traderIDs := []string{trader.GetID()}
	var traderIDPatterns []string

	// 获取已平仓仓位
	positions, err := store.Position().GetClosedPositionsByTraderFilters(traderIDs, traderIDPatterns, limit)
	if err != nil {
		SafeInternalError(c, "Get position history", err)
		return
	}

	// 获取统计数据
	stats, _ := store.Position().GetFullStatsByTraderFilters(traderIDs, traderIDPatterns)

	// 获取 symbol 统计
	symbolStats, _ := store.Position().GetSymbolStatsByTraderFilters(traderIDs, traderIDPatterns, 10)

	// 获取方向统计
	directionStats, _ := store.Position().GetDirectionStatsByTraderFilters(traderIDs, traderIDPatterns)

	c.JSON(http.StatusOK, gin.H{
		"positions":       positions,
		"stats":           stats,
		"symbol_stats":    symbolStats,
		"direction_stats": directionStats,
	})
}

// handleTrades 历史成交列表
func (s *Server) handleTrades(c *gin.Context) {
	_, traderID, err := s.getTraderFromQuery(c)
	if err != nil {
		SafeBadRequest(c, "Invalid trader ID")
		return
	}

	trader, err := s.traderManager.GetTrader(traderID)
	if err != nil {
		SafeNotFound(c, "Trader")
		return
	}

	// 获取可选查询参数
	symbol := c.Query("symbol")
	limitStr := c.DefaultQuery("limit", "100")
	limit := 100
	if l, err := strconv.Atoi(limitStr); err == nil && l > 0 {
		limit = l
	}

	// 规范化 symbol（如果缺少 USDT 后缀则添加）
	if symbol != "" {
		symbol = market.Normalize(symbol)
	}

	// 从存储获取成交记录
	store := trader.GetStore()
	if store == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Store not available"})
		return
	}

	allTrades, err := store.Position().GetRecentTrades(trader.GetID(), limit)
	if err != nil {
		SafeInternalError(c, "Get trades", err)
		return
	}

	// 如果指定了交易对象则进行过滤
	if symbol != "" {
		var result []any
		for _, trade := range allTrades {
			if trade.Symbol == symbol {
				result = append(result, trade)
			}
		}
		c.JSON(http.StatusOK, result)
		return
	}

	c.JSON(http.StatusOK, allTrades)
}

// handleOrders 订单列表（所有订单，包括开仓、平仓、止损、止盈等）
func (s *Server) handleOrders(c *gin.Context) {
	_, traderID, err := s.getTraderFromQuery(c)
	if err != nil {
		SafeBadRequest(c, "Invalid trader ID")
		return
	}

	trader, err := s.traderManager.GetTrader(traderID)
	if err != nil {
		SafeNotFound(c, "Trader")
		return
	}

	// 获取可选查询参数
	symbol := c.Query("symbol")
	statusFilter := c.Query("status") // NEW、FILLED、CANCELED 等
	limitStr := c.DefaultQuery("limit", "100")
	limit := 100
	if l, err := strconv.Atoi(limitStr); err == nil && l > 0 {
		limit = l
	}

	// 规范化 symbol（如果缺少 USDT 后缀则添加）
	if symbol != "" {
		symbol = market.Normalize(symbol)
	}

	// 从存储获取订单
	store := trader.GetStore()
	if store == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Store not available"})
		return
	}

	// 在数据库层应用筛选获取订单
	orders, err := store.Order().GetTraderOrdersFiltered(trader.GetID(), symbol, statusFilter, limit)
	if err != nil {
		SafeInternalError(c, "Get orders", err)
		return
	}

	c.JSON(http.StatusOK, orders)
}

// handleOrderFills 订单成交详情（指定订单的所有成交）
func (s *Server) handleOrderFills(c *gin.Context) {
	orderIDStr := c.Param("id")
	orderID, err := strconv.ParseInt(orderIDStr, 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid order ID"})
		return
	}

	_, traderID, err := s.getTraderFromQuery(c)
	if err != nil {
		SafeBadRequest(c, "Invalid trader ID")
		return
	}

	trader, err := s.traderManager.GetTrader(traderID)
	if err != nil {
		SafeNotFound(c, "Trader")
		return
	}

	store := trader.GetStore()
	if store == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Store not available"})
		return
	}

	// 获取此订单的成交，限定到该交易员（所有权边界）。
	fills, err := store.Order().GetOrderFills(traderID, orderID)
	if err != nil {
		SafeInternalError(c, "Get order fills", err)
		return
	}

	c.JSON(http.StatusOK, fills)
}

// handleOpenOrders 从交易所获取挂单（待触发 SL/TP）
func (s *Server) handleOpenOrders(c *gin.Context) {
	_, traderID, err := s.getTraderFromQuery(c)
	if err != nil {
		SafeBadRequest(c, "Invalid trader ID")
		return
	}

	trader, err := s.traderManager.GetTrader(traderID)
	if err != nil {
		SafeNotFound(c, "Trader")
		return
	}

	// 获取 symbol 参数（交易所查询必需）
	symbol := c.Query("symbol")
	if symbol == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "symbol parameter is required"})
		return
	}

	// 规范化交易符号
	symbol = market.Normalize(symbol)

	// 从交易所获取挂单
	openOrders, err := trader.GetOpenOrdersContext(c.Request.Context(), symbol)
	if err != nil {
		SafeInternalError(c, "Get open orders", err)
		return
	}

	c.JSON(http.StatusOK, openOrders)
}
