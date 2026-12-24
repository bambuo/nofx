package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// handleStatisticsFull 返回单个交易员完整的
// 计算表现指标：胜率、盈利因子、夏普比率、最大回撤，以及
// 平均盈利/亏损金额。这些指标来自该交易员的 CLOSED 仓位，
// 经由 store.Position().GetFullStatsByTraderFilters —— 与
// 策略引擎提供给 AI 的计算相同，因此仪表盘和模型看到一致的
// 数值。
//
// 现有 GET /statistics 端点只返回周期/仓位数量；此
// 端点则暴露终端仪表盘所需的更丰富交易质量指标。
func (s *Server) handleStatisticsFull(c *gin.Context) {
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

	traderIDs := []string{trader.GetID()}
	var traderIDPatterns []string

	stats, err := store.Position().GetFullStatsByTraderFilters(traderIDs, traderIDPatterns)
	if err != nil {
		SafeInternalError(c, "Get full statistics", err)
		return
	}

	c.JSON(http.StatusOK, stats)
}
