package types

import (
	"context"
	"time"
)

// RuntimeObserver 接收交易运行时的指标、实时变化信号与匿名遥测。
// 交易执行层只依赖该端口；具体适配器由装配层注入（见 nofx/observability）。
type RuntimeObserver interface {
	RecordCycle(traderID, traderName string, startedAt time.Time, durationMs int64, success bool)
	RecordAISuccess(traderID string, safeMode bool)
	RecordAIFailure(traderID string, consecutiveFailures int, safeMode bool)
	RecordOrderSync(traderID string, durationMs int64, err error)
	SetMarketDataAge(traderID string, ageMs int64, stale bool)
	SetProtectionCoverage(traderID string, tracked, protected, unprotected int)
	SetOpenOrders(traderID string, count int, oldestAgeMs int64)
	EmitEquity(traderID string)
	EmitDecisions(traderID string)
	EmitOrders(traderID string)
	EmitPositions(traderID string)
	TrackTrade(event TradeTelemetry)
}

// TradeTelemetry 是交易执行后的匿名遥测事件。
type TradeTelemetry struct {
	Exchange  string
	TradeType string
	Symbol    string
	AmountUSD float64
	Leverage  int
	UserID    string
	TraderID  string
}

// NoopRuntimeObserver 是无副作用的 RuntimeObserver 实现，可用于测试嵌入或关闭可观测性。
type NoopRuntimeObserver struct{}

func (NoopRuntimeObserver) RecordCycle(string, string, time.Time, int64, bool) {}
func (NoopRuntimeObserver) RecordAISuccess(string, bool)                       {}
func (NoopRuntimeObserver) RecordAIFailure(string, int, bool)                  {}
func (NoopRuntimeObserver) RecordOrderSync(string, int64, error)               {}
func (NoopRuntimeObserver) SetMarketDataAge(string, int64, bool)               {}
func (NoopRuntimeObserver) SetProtectionCoverage(string, int, int, int)        {}
func (NoopRuntimeObserver) SetOpenOrders(string, int, int64)                   {}
func (NoopRuntimeObserver) EmitEquity(string)                                  {}
func (NoopRuntimeObserver) EmitDecisions(string)                               {}
func (NoopRuntimeObserver) EmitOrders(string)                                  {}
func (NoopRuntimeObserver) EmitPositions(string)                               {}
func (NoopRuntimeObserver) TrackTrade(TradeTelemetry)                          {}

type runtimeObserverContextKey struct{}

// WithRuntimeObserver 将观察者放入 context，供无法直接持有 trader 依赖的
// 子包（如订单同步循环）读取。
func WithRuntimeObserver(ctx context.Context, observer RuntimeObserver) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if observer == nil {
		return ctx
	}
	return context.WithValue(ctx, runtimeObserverContextKey{}, observer)
}

// RuntimeObserverFromContext 读取 context 中的观察者；未设置时返回 nil。
func RuntimeObserverFromContext(ctx context.Context) RuntimeObserver {
	if ctx == nil {
		return nil
	}
	observer, _ := ctx.Value(runtimeObserverContextKey{}).(RuntimeObserver)
	return observer
}
