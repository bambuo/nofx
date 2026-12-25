package api

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"nofx/logger"
	"nofx/store"

	"github.com/gin-gonic/gin"
)

// PublicTraderSummary 是公开交易员列表条目。
type PublicTraderSummary struct {
	TraderID      string  `json:"trader_id"`
	TraderName    string  `json:"trader_name"`
	AIModel       string  `json:"ai_model"`
	Exchange      string  `json:"exchange"`
	IsRunning     bool    `json:"is_running"`
	TotalEquity   float64 `json:"total_equity"`
	TotalPnL      float64 `json:"total_pnl"`
	TotalPnLPct   float64 `json:"total_pnl_pct"`
	PositionCount int     `json:"position_count"`
	MarginUsedPct float64 `json:"margin_used_pct"`
}

// EquityHistoryPoint 是批量净值历史的数据点。
type EquityHistoryPoint struct {
	Timestamp        time.Time `json:"timestamp"`
	TotalEquity      float64   `json:"total_equity"`
	AvailableBalance float64   `json:"available_balance"`
	TotalPnL         float64   `json:"total_pnl"`
	TotalPnLPct      float64   `json:"total_pnl_pct"`
	Balance          float64   `json:"balance"`
}

// EquityHistoryBatchResponse 是批量净值历史响应。
type EquityHistoryBatchResponse struct {
	Histories map[string][]EquityHistoryPoint `json:"histories"`
	Count     int                             `json:"count"`
	Errors    map[string]string               `json:"errors,omitempty"`
}

// PublicTraderConfig 是公开交易员配置响应。
type PublicTraderConfig struct {
	TraderID   string `json:"trader_id"`
	TraderName string `json:"trader_name"`
	AIModel    string `json:"ai_model"`
	Exchange   string `json:"exchange"`
	IsRunning  bool   `json:"is_running"`
	AIProvider string `json:"ai_provider"`
	StartTime  string `json:"start_time"`
}

// handleDecisions 决策日志列表
func (s *Server) handleDecisions(c *gin.Context) {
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

	// 获取所有历史决策记录（不限量）
	records, err := trader.GetStore().Decision().GetLatestRecords(trader.GetID(), 10000)
	if err != nil {
		SafeInternalError(c, "Get decision log", err)
		return
	}

	c.JSON(http.StatusOK, records)
}

// handleLatestDecisions 最新决策日志（最新在前，支持 limit 参数）
func (s *Server) handleLatestDecisions(c *gin.Context) {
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

	// 从查询参数获取 limit，默认 5
	limit := 5
	if limitStr := c.Query("limit"); limitStr != "" {
		if parsedLimit, err := strconv.Atoi(limitStr); err == nil && parsedLimit > 0 {
			limit = min(parsedLimit,
				// 最大 100 以防止滥用
				100)
		}
	}

	records, err := trader.GetStore().Decision().GetLatestRecords(trader.GetID(), limit)
	if err != nil {
		SafeInternalError(c, "Get decision log", err)
		return
	}

	// 反转数组使最新记录在前（用于列表显示）
	// GetLatestRecords 返回从旧到新（用于图表），此处需要从新到旧
	for i, j := 0, len(records)-1; i < j; i, j = i+1, j-1 {
		records[i], records[j] = records[j], records[i]
	}

	c.JSON(http.StatusOK, records)
}

// handleStatistics 统计信息
func (s *Server) handleStatistics(c *gin.Context) {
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

	stats, err := trader.GetStore().Decision().GetStatistics(trader.GetID())
	if err != nil {
		SafeInternalError(c, "Get statistics", err)
		return
	}

	c.JSON(http.StatusOK, stats)
}

// handleCompetition 竞赛概览（对比所有交易员）
func (s *Server) handleCompetition(c *gin.Context) {
	userID := c.GetString("user_id")

	// 确保用户的交易员已加载到内存
	err := s.traderManager.LoadUserTradersFromStore(s.store, userID)
	if err != nil {
		logger.Infof("⚠️ 加载用户 %s 的交易员失败：%v", userID, err)
	}

	competition, err := s.traderManager.GetCompetitionData()
	if err != nil {
		SafeInternalError(c, "Get competition data", err)
		return
	}

	c.JSON(http.StatusOK, competition)
}

// handleEquityHistory 返回交易员的净值历史。此端点是
// 公开的（供竞赛排行榜使用），因此不能使用
// 已认证的 getTraderFromQuery 辅助函数。它改为验证
// 请求的交易员已通过 show_in_competition=true 明确选择加入公开竞赛。
// 未设置此标志的交易员不会被公开。
func (s *Server) handleEquityHistory(c *gin.Context) {
	traderID := c.Query("trader_id")
	if traderID == "" {
		SafeBadRequest(c, "trader_id is required")
		return
	}
	trader, err := s.store.Trader().GetByID(traderID)
	if err != nil || trader == nil {
		SafeNotFound(c, "Trader")
		return
	}
	if !trader.ShowInCompetition {
		// 不要泄露私有交易员的存在；统一报告为未找到。
		SafeNotFound(c, "Trader")
		return
	}

	// 从新的净值表获取净值历史数据
	// 每周期 3 分钟：10000 条记录约等于 20 天数据
	snapshots, err := s.store.Equity().GetLatest(traderID, 10000)
	if err != nil {
		SafeInternalError(c, "Get historical data", err)
		return
	}

	if len(snapshots) == 0 {
		c.JSON(http.StatusOK, []any{})
		return
	}

	// 构建收益率历史数据点
	type EquityPoint struct {
		Timestamp        string  `json:"timestamp"`
		TotalEquity      float64 `json:"total_equity"`      // 账户净值（钱包余额 + 未实现盈亏）
		AvailableBalance float64 `json:"available_balance"` // 可用余额
		TotalPnL         float64 `json:"total_pnl"`         // 总 PnL（未实现盈亏）
		TotalPnLPct      float64 `json:"total_pnl_pct"`     // 总 PnL 百分比
		PositionCount    int     `json:"position_count"`    // 仓位数量
		MarginUsedPct    float64 `json:"margin_used_pct"`   // 已用保证金百分比
	}

	initialBalance := trader.InitialBalance
	if initialBalance <= 0 {
		initialBalance = snapshots[0].TotalEquity
	}
	if initialBalance == 0 {
		initialBalance = 1 // 避免除以零
	}

	var history []EquityPoint
	var lastSnapshotTime time.Time
	for _, snap := range snapshots {
		totalPnL := snap.TotalEquity - initialBalance
		totalPnLPct := 0.0
		if initialBalance > 0 {
			totalPnLPct = (totalPnL / initialBalance) * 100
		}

		history = append(history, EquityPoint{
			Timestamp:        snap.Timestamp.Format("2006-01-02 15:04:05"),
			TotalEquity:      snap.TotalEquity,
			AvailableBalance: equitySnapshotAvailableBalance(snap),
			TotalPnL:         totalPnL,
			TotalPnLPct:      totalPnLPct,
			PositionCount:    snap.PositionCount,
			MarginUsedPct:    snap.MarginUsedPct,
		})
		if snap.Timestamp.After(lastSnapshotTime) {
			lastSnapshotTime = snap.Timestamp
		}
	}

	if runtimeTrader, err := s.traderManager.GetTrader(traderID); err == nil {
		if accountInfo, err := runtimeTrader.GetAccountInfo(); err == nil && time.Since(lastSnapshotTime) > 30*time.Second {
			totalEquity := accountInfo.TotalEquity
			totalPnL := totalEquity - initialBalance
			totalPnLPct := 0.0
			if initialBalance > 0 {
				totalPnLPct = (totalPnL / initialBalance) * 100
			}
			history = append(history, EquityPoint{
				Timestamp:        time.Now().UTC().Format("2006-01-02 15:04:05"),
				TotalEquity:      totalEquity,
				AvailableBalance: accountInfo.AvailableBalance,
				TotalPnL:         totalPnL,
				TotalPnLPct:      totalPnLPct,
				PositionCount:    accountInfo.PositionCount,
				MarginUsedPct:    accountInfo.MarginUsedPct,
			})
		}
	}

	c.JSON(http.StatusOK, history)
}

func equitySnapshotAvailableBalance(snap *store.EquitySnapshot) float64 {
	if snap == nil {
		return 0
	}
	if snap.AvailableBalance != 0 || snap.PositionCount > 0 {
		return snap.AvailableBalance
	}
	return snap.Balance
}

// handlePublicTraderList 获取公开交易员列表（无需身份验证）
func (s *Server) handlePublicTraderList(c *gin.Context) {
	// 获取所有用户的交易员信息
	competition, err := s.traderManager.GetCompetitionData()
	if err != nil {
		SafeInternalError(c, "Get trader list", err)
		return
	}

	// 返回交易员基本信息，过滤敏感信息
	result := make([]PublicTraderSummary, 0, len(competition.Traders))
	for _, trader := range competition.Traders {
		result = append(result, PublicTraderSummary{
			TraderID: trader.TraderID, TraderName: trader.TraderName, AIModel: trader.AIModel, Exchange: trader.Exchange,
			IsRunning: trader.IsRunning, TotalEquity: trader.TotalEquity, TotalPnL: trader.TotalPnL,
			TotalPnLPct: trader.TotalPnLPct, PositionCount: trader.PositionCount, MarginUsedPct: trader.MarginUsedPct,
		})
	}

	c.JSON(http.StatusOK, result)
}

// handlePublicCompetition 获取公开竞赛数据（无需身份验证）
func (s *Server) handlePublicCompetition(c *gin.Context) {
	competition, err := s.traderManager.GetCompetitionData()
	if err != nil {
		SafeInternalError(c, "Get competition data", err)
		return
	}

	c.JSON(http.StatusOK, competition)
}

// handleTopTraders 获取前 5 名交易员数据（无需身份验证，用于表现对比）
func (s *Server) handleTopTraders(c *gin.Context) {
	topTraders, err := s.traderManager.GetTopTradersData()
	if err != nil {
		SafeInternalError(c, "Get top traders data", err)
		return
	}

	c.JSON(http.StatusOK, topTraders)
}

// handleEquityHistoryBatch 批量获取多个交易员的收益率历史数据（无需身份验证，用于表现对比）
// 支持可选的 'hours' 参数按时间范围过滤数据（例如 hours=24 表示最近 24 小时）
func (s *Server) handleEquityHistoryBatch(c *gin.Context) {
	var requestBody struct {
		TraderIDs []string `json:"trader_ids"`
		Hours     int      `json:"hours"` // 可选：筛选最近 N 小时（0 = 全部数据）
	}

	// 尝试解析 POST 请求 JSON 体
	if err := c.ShouldBindJSON(&requestBody); err != nil {
		// 如果 JSON 解析失败，尝试从查询参数获取（兼容 GET 请求）
		traderIDsParam := c.Query("trader_ids")
		if traderIDsParam == "" {
			// 如果未指定 trader_ids，返回前 5 名的历史数据
			topTraders, err := s.traderManager.GetTopTradersData()
			if err != nil {
				SafeInternalError(c, "Get top traders", err)
				return
			}

			// 提取交易员 ID
			traderIDs := make([]string, 0, len(topTraders.Traders))
			for _, trader := range topTraders.Traders {
				if trader.TraderID != "" {
					traderIDs = append(traderIDs, trader.TraderID)
				}
			}

			// 从查询参数解析 hours
			hoursParam := c.Query("hours")
			hours := 0
			if hoursParam != "" {
				fmt.Sscanf(hoursParam, "%d", &hours)
			}

			result := s.getEquityHistoryForTraders(traderIDs, hours)
			c.JSON(http.StatusOK, result)
			return
		}

		// 解析以逗号分隔的交易员 ID
		requestBody.TraderIDs = strings.Split(traderIDsParam, ",")
		for i := range requestBody.TraderIDs {
			requestBody.TraderIDs[i] = strings.TrimSpace(requestBody.TraderIDs[i])
		}

		// 从查询参数解析 hours
		hoursParam := c.Query("hours")
		if hoursParam != "" {
			fmt.Sscanf(hoursParam, "%d", &requestBody.Hours)
		}
	}

	// 最多限制 20 个交易员，防止请求过大
	if len(requestBody.TraderIDs) > 20 {
		requestBody.TraderIDs = requestBody.TraderIDs[:20]
	}

	result := s.getEquityHistoryForTraders(requestBody.TraderIDs, requestBody.Hours)
	c.JSON(http.StatusOK, result)
}

// getEquityHistoryForTraders 获取多个交易员的历史数据
// 直接查询数据库，不依赖内存中的交易员（因此重启后仍可获取历史数据）
// 同时追加当前实时数据点，确保图表与排行榜一致
// hours：筛选最近 N 小时（0 = 使用默认的 500 条记录上限）
func (s *Server) getEquityHistoryForTraders(traderIDs []string, hours int) EquityHistoryBatchResponse {
	histories := make(map[string][]EquityHistoryPoint)
	errors := make(map[string]string)

	// 所有实时数据点使用同一个一致的时间戳
	now := time.Now()

	// 预先获取所有交易员的初始余额
	initialBalances := make(map[string]float64)
	for _, traderID := range traderIDs {
		if traderID == "" {
			continue
		}
		// 从数据库获取交易员初始余额（使用不要求 userID 的 GetByID）
		trader, err := s.store.Trader().GetByID(traderID)
		if err == nil && trader != nil && trader.InitialBalance > 0 {
			initialBalances[traderID] = trader.InitialBalance
		}
	}

	for _, traderID := range traderIDs {
		if traderID == "" {
			continue
		}

		// 从新的净值表获取净值历史数据
		var snapshots []*store.EquitySnapshot
		var err error

		if hours > 0 {
			// 按时间范围过滤
			startTime := now.Add(-time.Duration(hours) * time.Hour)
			snapshots, err = s.store.Equity().GetByTimeRange(traderID, startTime, now)
		} else {
			// 默认：获取最新 500 条记录
			snapshots, err = s.store.Equity().GetLatest(traderID, 500)
		}
		if err != nil {
			logger.Errorf("[API] 获取 %s 的净值历史失败：%v", traderID, err)
			errors[traderID] = "Failed to get historical data"
			continue
		}

		// 获取初始余额以计算 PnL 百分比
		initialBalance := initialBalances[traderID]
		if initialBalance <= 0 && len(snapshots) > 0 {
			// 如果未配置初始余额，使用首个快照的净值作为基准
			initialBalance = snapshots[0].TotalEquity
		}

		// 构建带 PnL 百分比的收益率历史数据
		history := make([]EquityHistoryPoint, 0, len(snapshots)+1)
		var lastSnapshotTime time.Time
		for _, snap := range snapshots {
			totalPnL := snap.TotalEquity - initialBalance
			// 计算 PnL 百分比：(current_equity - initial_balance) / initial_balance * 100
			pnlPct := 0.0
			if initialBalance > 0 {
				pnlPct = totalPnL / initialBalance * 100
			}

			history = append(history, EquityHistoryPoint{
				Timestamp: snap.Timestamp, TotalEquity: snap.TotalEquity,
				AvailableBalance: equitySnapshotAvailableBalance(snap), TotalPnL: totalPnL,
				TotalPnLPct: pnlPct, Balance: snap.Balance,
			})
			if snap.Timestamp.After(lastSnapshotTime) {
				lastSnapshotTime = snap.Timestamp
			}
		}

		// 追加当前实时数据点，确保图表与排行榜一致
		// 这确保最新数据点始终为实时值，而不是可能陈旧的快照
		if trader, err := s.traderManager.GetTrader(traderID); err == nil {
			if accountInfo, err := trader.GetAccountInfo(); err == nil {
				// 仅当距上次快照超过 30 秒时才追加
				if now.Sub(lastSnapshotTime) > 30*time.Second {
					totalEquity := accountInfo.TotalEquity
					totalPnL := totalEquity - initialBalance
					walletBalance := accountInfo.WalletBalance
					pnlPct := 0.0
					if initialBalance > 0 {
						pnlPct = (totalEquity - initialBalance) / initialBalance * 100
					}

					history = append(history, EquityHistoryPoint{
						Timestamp: now, TotalEquity: totalEquity, AvailableBalance: accountInfo.AvailableBalance,
						TotalPnL: totalPnL, TotalPnLPct: pnlPct, Balance: walletBalance,
					})
				}
			}
		}

		histories[traderID] = history
	}

	result := EquityHistoryBatchResponse{Histories: histories, Count: len(histories)}
	if len(errors) > 0 {
		result.Errors = errors
	}
	return result
}

// handleGetPublicTraderConfig 获取公开交易员配置信息（无需身份验证，不含敏感信息）
func (s *Server) handleGetPublicTraderConfig(c *gin.Context) {
	traderID := c.Param("id")
	if traderID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Trader ID cannot be empty"})
		return
	}

	trader, err := s.traderManager.GetTrader(traderID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Trader does not exist"})
		return
	}

	// 获取交易员状态信息
	status := trader.GetStatus()

	// 仅返回公开配置信息，不包含 API 密钥等敏感数据
	result := PublicTraderConfig{
		TraderID: trader.GetID(), TraderName: trader.GetName(), AIModel: trader.GetAIModel(),
		Exchange: trader.GetExchange(), IsRunning: status.IsRunning, AIProvider: status.AIProvider,
		StartTime: status.StartTime,
	}

	c.JSON(http.StatusOK, result)
}
