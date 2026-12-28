package observability

import (
	"sync"
	"testing"
	"time"

	"nofx/metrics"
	"nofx/realtime"
	trailertypes "nofx/trader/types"
)

func TestRuntimeObserverForwardsRealtimeEvents(t *testing.T) {
	var mu sync.Mutex
	var events []realtime.Event
	realtime.SetSink(func(ev realtime.Event) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	})
	t.Cleanup(func() { realtime.SetSink(nil) })

	observer := NewRuntimeObserver()
	observer.EmitEquity("tr-1")
	observer.EmitDecisions("tr-1")
	observer.EmitOrders("tr-1")
	observer.EmitPositions("tr-1")

	mu.Lock()
	defer mu.Unlock()
	want := []realtime.Event{
		{TraderID: "tr-1", Domain: realtime.ChannelEquity},
		{TraderID: "tr-1", Domain: realtime.ChannelDecisions},
		{TraderID: "tr-1", Domain: realtime.ChannelOrders},
		{TraderID: "tr-1", Domain: realtime.ChannelPositions},
	}
	if len(events) != len(want) {
		t.Fatalf("事件数量错误：期望 %d，实际 %d: %+v", len(want), len(events), events)
	}
	for i := range want {
		if events[i] != want[i] {
			t.Fatalf("第 %d 个事件错误：期望 %+v，实际 %+v", i, want[i], events[i])
		}
	}
}

func TestRuntimeObserverForwardsMetrics(t *testing.T) {
	metrics.Reset()
	t.Cleanup(metrics.Reset)

	observer := NewRuntimeObserver()
	started := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	observer.RecordCycle("tr-metrics", "指标测试", started, 1234, true)
	observer.RecordAIFailure("tr-metrics", 2, true)
	observer.RecordOrderSync("tr-metrics", 250, nil)
	observer.SetMarketDataAge("tr-metrics", 60000, true)
	observer.SetProtectionCoverage("tr-metrics", 1, 1, 0)
	observer.SetOpenOrders("tr-metrics", 2, 1500)

	health, ok := metrics.Default().Get("tr-metrics")
	if !ok {
		t.Fatal("指标注册表未记录该交易员")
	}
	if health.TraderName != "指标测试" || health.CycleCount != 1 || health.LastCycleDurationMs != 1234 ||
		!health.LastCycleSuccess || health.AIConsecutiveFailures != 2 || !health.SafeMode ||
		health.OrderSyncLastDurationMs != 250 || health.MarketDataAgeMs != 60000 || !health.StaleMarketData ||
		health.ProtectionTracked != 1 || health.ProtectedPositions != 1 ||
		health.OpenOrders != 2 || health.OldestOpenOrderAgeMs != 1500 {
		t.Fatalf("指标转发错误：%+v", health)
	}

	observer.RecordAISuccess("tr-metrics", false)
	health, _ = metrics.Default().Get("tr-metrics")
	if health.AIConsecutiveFailures != 0 || health.SafeMode {
		t.Fatalf("AI 成功指标未清零失败计数：%+v", health)
	}
}

func TestRuntimeObserverTrackTradeDoesNotRequireNetwork(t *testing.T) {
	// 遥测默认未启用，转发调用应为安全的空操作。
	NewRuntimeObserver().TrackTrade(trailertypes.TradeTelemetry{
		Exchange: "indodax", TradeType: "open_long", Symbol: "BTCUSDT",
		AmountUSD: 100, Leverage: 2, UserID: "u1", TraderID: "tr-1",
	})
}
