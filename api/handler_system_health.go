package api

import (
	"net/http"
	"sort"
	"time"

	"nofx/logger"
	"nofx/metrics"

	"github.com/gin-gonic/gin"
)

// handleSystemHealth 返回交易运行健康快照（需要认证）。
//
// 汇总每个交易员的周期耗时、AI 连续失败、订单同步延迟与失败次数、
// 行情新鲜度、保护覆盖数量与未完结订单年龄，用于回答
// 「这个交易员为什么没有下单」这类排障问题，而不必翻日志。
func (s *Server) handleSystemHealth(c *gin.Context) {
	dbStatus := "ok"
	if s.store != nil {
		if err := s.store.GormDB().Exec("SELECT 1").Error; err != nil {
			dbStatus = "unavailable"
			logger.Errorf("[系统健康] 数据库探测失败：%v", err)
		}
	}

	snapshot := metrics.Default().Snapshot()
	byID := make(map[string]metrics.TraderHealth, len(snapshot))
	for _, h := range snapshot {
		byID[h.TraderID] = h
	}

	health := make([]metrics.TraderHealth, 0, len(byID))
	if s.traderManager != nil {
		for id, at := range s.traderManager.GetAllTraders() {
			h, ok := byID[id]
			if !ok {
				h = metrics.TraderHealth{TraderID: id}
			}
			status := at.GetStatus()
			h.TraderName = status.TraderName
			h.IsRunning = status.IsRunning
			health = append(health, h)
			delete(byID, id)
		}
	}
	// 仍在 registry 但已不在内存中的交易员（已停止）：保留其最后指标。
	for _, h := range byID {
		health = append(health, h)
	}
	sort.Slice(health, func(i, j int) bool { return health[i].TraderID < health[j].TraderID })

	degraded := dbStatus != "ok"
	for _, h := range health {
		// 缺保护只在「本进程跟踪到仓位」时才算异常：重启后本进程未跟踪
		// 任何仓位，此时 uncovered 不代表缺失保护。
		missingProtection := h.ProtectionTracked > 0 && h.UnprotectedPositions > 0
		if h.StaleMarketData || h.OrderSyncConsecutiveFailures > 0 ||
			missingProtection || h.AIConsecutiveFailures > 0 {
			degraded = true
			break
		}
	}

	status := "ok"
	if degraded {
		status = "degraded"
	}
	c.JSON(http.StatusOK, gin.H{
		"status":       status,
		"generated_at": time.Now().UTC().Format(time.RFC3339),
		"database":     dbStatus,
		"traders":      health,
	})
}
