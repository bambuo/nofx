package api

import (
	"errors"
	"net/http"
	"strconv"

	"nofx/market"

	"github.com/gin-gonic/gin"
)

// handleKlines K 线数据（按 exchange 路由到对应数据源，统一由 market.GetKlines 提供）
func (s *Server) handleKlines(c *gin.Context) {
	// 获取查询参数
	symbol := c.Query("symbol")
	if symbol == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "symbol parameter is required"})
		return
	}

	interval := c.DefaultQuery("interval", "5m")
	exchange := c.DefaultQuery("exchange", "binance") // 为向后兼容默认使用 binance
	limitStr := c.DefaultQuery("limit", "1000")
	limit, err := strconv.Atoi(limitStr)
	if err != nil || limit <= 0 {
		limit = 1000
	}

	// Coinank API 每次请求最多返回 1500 根 K 线
	if limit > 1500 {
		limit = 1500
	}

	klines, err := market.GetKlines(c.Request.Context(), symbol, interval, exchange, limit)
	if err != nil {
		SafeInternalError(c, "Get klines", err)
		return
	}

	c.JSON(http.StatusOK, klines)
}

// handleSymbols 返回指定交易所的可用 symbol（数据源与分类/展示元数据由 market.ListSymbols 提供）
func (s *Server) handleSymbols(c *gin.Context) {
	exchange := c.DefaultQuery("exchange", "hyperliquid")

	symbols, err := market.ListSymbols(c.Request.Context(), exchange)
	if err != nil {
		if errors.Is(err, market.ErrUnsupportedSymbolExchange) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Unsupported exchange for symbol listing"})
			return
		}
		SafeInternalError(c, "Get exchange symbols", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"exchange": exchange,
		"symbols":  symbols,
		"count":    len(symbols),
	})
}
