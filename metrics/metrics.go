// Package metrics 提供进程内的交易运行指标注册表。
//
// 这些指标只在当前进程内聚合，不外发、不落库（需要留痕的耗时另由
// decision_records 承载）；外发统计由 telemetry 包负责，二者互不重叠。
//
// 用途：回答「这个交易员为什么没有下单/为什么数据不对」这类问题，
// 避免只能翻日志。
package metrics

import (
	"sync"
	"sync/atomic"
	"time"
)

// TraderHealth 汇总单个交易员的运行健康指标。
type TraderHealth struct {
	TraderID   string `json:"trader_id"`
	TraderName string `json:"trader_name,omitempty"`
	// IsRunning 由 API 层按内存中的交易员状态回填。
	IsRunning bool `json:"is_running"`

	// 交易周期
	LastCycleStartedAt    string `json:"last_cycle_started_at,omitempty"` // RFC3339
	LastCycleDurationMs   int64  `json:"last_cycle_duration_ms"`
	LastCycleSuccess      bool   `json:"last_cycle_success"`
	CycleCount            int64  `json:"cycle_count"`
	AIConsecutiveFailures int    `json:"ai_consecutive_failures"`
	SafeMode              bool   `json:"safe_mode"`

	// 订单同步
	OrderSyncLastOKAt            string `json:"order_sync_last_ok_at,omitempty"` // RFC3339
	OrderSyncLastDurationMs      int64  `json:"order_sync_last_duration_ms"`
	OrderSyncConsecutiveFailures int    `json:"order_sync_consecutive_failures"`
	OrderSyncLastError           string `json:"order_sync_last_error,omitempty"`

	// 行情新鲜度（距最新 K 线的时间）
	MarketDataAgeMs int64 `json:"market_data_age_ms"`
	StaleMarketData bool  `json:"stale_market_data"`

	// 保护覆盖。
	// ProtectedPositions/UnprotectedPositions 只统计本进程内跟踪到的仓位；
	// ProtectionTracked 是本进程跟踪到的待开仓数量，为 0 表示本进程
	// 未跟踪任何仓位（此时 UnprotectedPositions 不代表缺失保护）。
	ProtectionTracked    int `json:"protection_tracked"`
	ProtectedPositions   int `json:"protected_positions"`
	UnprotectedPositions int `json:"unprotected_positions"`

	// 未完结订单
	OpenOrders           int   `json:"open_orders"`
	OldestOpenOrderAgeMs int64 `json:"oldest_open_order_age_ms"`
}

// Registry 是并发安全的指标容器，按交易员聚合。
type Registry struct {
	mu      sync.Mutex
	traders map[string]*TraderHealth
}

func NewRegistry() *Registry {
	return &Registry{traders: make(map[string]*TraderHealth)}
}

// defaultRegistry 是进程内默认注册表。用原子指针保存，使 Reset 与并发读取安全。
var defaultRegistry atomic.Pointer[Registry]

func init() {
	defaultRegistry.Store(NewRegistry())
}

// Default 返回进程内默认注册表。
func Default() *Registry { return defaultRegistry.Load() }

// Reset 清空默认注册表（供测试隔离使用）。
func Reset() {
	defaultRegistry.Store(NewRegistry())
}

func (r *Registry) ensure(traderID string) *TraderHealth {
	if r.traders == nil {
		r.traders = make(map[string]*TraderHealth)
	}
	h, ok := r.traders[traderID]
	if !ok {
		h = &TraderHealth{TraderID: traderID}
		r.traders[traderID] = h
	}
	return h
}

// RecordCycle 记录一次交易周期的起止与结果。
func (r *Registry) RecordCycle(traderID, traderName string, startedAt time.Time, durationMs int64, success bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.ensure(traderID)
	if traderName != "" {
		h.TraderName = traderName
	}
	h.LastCycleStartedAt = formatTime(startedAt)
	h.LastCycleDurationMs = durationMs
	h.LastCycleSuccess = success
	h.CycleCount++
}

// RecordAISuccess 记录一次成功的 AI 调用（清零连续失败计数）。
func (r *Registry) RecordAISuccess(traderID string, safeMode bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.ensure(traderID)
	h.AIConsecutiveFailures = 0
	h.SafeMode = safeMode
}

// RecordAIFailure 记录一次 AI 调用失败。
func (r *Registry) RecordAIFailure(traderID string, consecutiveFailures int, safeMode bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.ensure(traderID)
	h.AIConsecutiveFailures = consecutiveFailures
	h.SafeMode = safeMode
}

// RecordOrderSync 记录一轮订单同步的结果与耗时。
func (r *Registry) RecordOrderSync(traderID string, durationMs int64, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.ensure(traderID)
	h.OrderSyncLastDurationMs = durationMs
	if err != nil {
		h.OrderSyncConsecutiveFailures++
		h.OrderSyncLastError = err.Error()
		return
	}
	h.OrderSyncConsecutiveFailures = 0
	h.OrderSyncLastError = ""
	h.OrderSyncLastOKAt = formatTime(time.Now().UTC())
}

// SetMarketDataAge 记录行情新鲜度（距最新 K 线的毫秒数）。
func (r *Registry) SetMarketDataAge(traderID string, ageMs int64, stale bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.ensure(traderID)
	h.MarketDataAgeMs = ageMs
	h.StaleMarketData = stale
}

// SetProtectionCoverage 记录保护覆盖数量。
// 注意：只反映本进程内跟踪到的仓位，进程重启后历史仓位不在统计内；
// tracked 为 0 表示本进程未跟踪任何仓位，此时 uncovered 不代表缺失保护。
func (r *Registry) SetProtectionCoverage(traderID string, tracked, protected, unprotected int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.ensure(traderID)
	h.ProtectionTracked = tracked
	h.ProtectedPositions = protected
	h.UnprotectedPositions = unprotected
}

// formatTime 以 RFC3339 输出时刻；零值返回空串（序列化时可省略）。
func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// SetOpenOrders 记录未完结订单数量与最老订单年龄。
func (r *Registry) SetOpenOrders(traderID string, count int, oldestAgeMs int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.ensure(traderID)
	h.OpenOrders = count
	h.OldestOpenOrderAgeMs = oldestAgeMs
}

// Snapshot 返回所有交易员指标的副本（按交易员 ID 排序）。
func (r *Registry) Snapshot() []TraderHealth {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]TraderHealth, 0, len(r.traders))
	for _, h := range r.traders {
		out = append(out, *h)
	}
	sortByTraderID(out)
	return out
}

// Get 返回单个交易员的指标副本；不存在时返回 false。
func (r *Registry) Get(traderID string) (TraderHealth, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	h, ok := r.traders[traderID]
	if !ok {
		return TraderHealth{}, false
	}
	return *h, true
}

func sortByTraderID(items []TraderHealth) {
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && items[j].TraderID < items[j-1].TraderID; j-- {
			items[j], items[j-1] = items[j-1], items[j]
		}
	}
}
