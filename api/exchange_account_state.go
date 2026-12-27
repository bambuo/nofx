package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// handleGetExchangeAccountStates 返回用户各交易所账户的连通性与余额摘要。
// 探测、缓存与分类逻辑位于 service.ExchangeAccountStateService。
func (s *Server) handleGetExchangeAccountStates(c *gin.Context) {
	userID := c.GetString("user_id")

	states, err := s.exchangeAccountStates.List(c.Request.Context(), userID)
	if err != nil {
		SafeInternalError(c, "Failed to get exchange account states", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{"states": states})
}
