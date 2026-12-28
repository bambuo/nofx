// Package observability 提供横切可观测性端口的基础设施适配器：
// 把交易运行时观察者端口转发到 metrics、realtime 与 telemetry。
// 业务/执行层只依赖端口接口，由 main 装配层选择并安装具体实现。
package observability

import (
	"time"

	"nofx/metrics"
	"nofx/realtime"
	"nofx/telemetry"
	trailertypes "nofx/trader/types"
)

type runtimeObserver struct{}

// NewRuntimeObserver 返回基于进程内指标、WebSocket 推送与匿名遥测的运行时观察者。
func NewRuntimeObserver() trailertypes.RuntimeObserver {
	return runtimeObserver{}
}

var _ trailertypes.RuntimeObserver = runtimeObserver{}

func (runtimeObserver) RecordCycle(traderID, traderName string, startedAt time.Time, durationMs int64, success bool) {
	metrics.Default().RecordCycle(traderID, traderName, startedAt, durationMs, success)
}

func (runtimeObserver) RecordAISuccess(traderID string, safeMode bool) {
	metrics.Default().RecordAISuccess(traderID, safeMode)
}

func (runtimeObserver) RecordAIFailure(traderID string, consecutiveFailures int, safeMode bool) {
	metrics.Default().RecordAIFailure(traderID, consecutiveFailures, safeMode)
}

func (runtimeObserver) RecordOrderSync(traderID string, durationMs int64, err error) {
	metrics.Default().RecordOrderSync(traderID, durationMs, err)
}

func (runtimeObserver) SetMarketDataAge(traderID string, ageMs int64, stale bool) {
	metrics.Default().SetMarketDataAge(traderID, ageMs, stale)
}

func (runtimeObserver) SetProtectionCoverage(traderID string, tracked, protected, unprotected int) {
	metrics.Default().SetProtectionCoverage(traderID, tracked, protected, unprotected)
}

func (runtimeObserver) SetOpenOrders(traderID string, count int, oldestAgeMs int64) {
	metrics.Default().SetOpenOrders(traderID, count, oldestAgeMs)
}

func (runtimeObserver) EmitEquity(traderID string) {
	realtime.Emit(realtime.Event{TraderID: traderID, Domain: realtime.ChannelEquity})
}

func (runtimeObserver) EmitDecisions(traderID string) {
	realtime.Emit(realtime.Event{TraderID: traderID, Domain: realtime.ChannelDecisions})
}

func (runtimeObserver) EmitOrders(traderID string) {
	realtime.Emit(realtime.Event{TraderID: traderID, Domain: realtime.ChannelOrders})
}

func (runtimeObserver) EmitPositions(traderID string) {
	realtime.Emit(realtime.Event{TraderID: traderID, Domain: realtime.ChannelPositions})
}

func (runtimeObserver) TrackTrade(event trailertypes.TradeTelemetry) {
	telemetry.TrackTrade(telemetry.TradeEvent{
		Exchange:  event.Exchange,
		TradeType: event.TradeType,
		Symbol:    event.Symbol,
		AmountUSD: event.AmountUSD,
		Leverage:  event.Leverage,
		UserID:    event.UserID,
		TraderID:  event.TraderID,
	})
}
