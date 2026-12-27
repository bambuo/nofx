package metrics

import (
	"errors"
	"testing"
	"time"
)

func TestRegistryRecordsCycleAndSync(t *testing.T) {
	r := NewRegistry()
	start := time.Now().UTC()
	r.RecordCycle("tr-1", "交易员A", start, 1234, true)

	r.RecordOrderSync("tr-1", 55, nil)
	r.RecordOrderSync("tr-1", 60, errors.New("boom"))

	r.SetMarketDataAge("tr-1", 900000, true)
	r.SetProtectionCoverage("tr-1", 3, 1, 2)
	r.SetOpenOrders("tr-1", 3, 42000)
	r.RecordAIFailure("tr-1", 2, true)

	snap := r.Snapshot()
	if len(snap) != 1 {
		t.Fatalf("应有 1 个交易员指标，实际 %d", len(snap))
	}
	h := snap[0]
	if h.TraderID != "tr-1" || h.TraderName != "交易员A" {
		t.Fatalf("交易员标识错误：%+v", h)
	}
	if h.LastCycleDurationMs != 1234 || !h.LastCycleSuccess || h.CycleCount != 1 {
		t.Fatalf("周期指标错误：%+v", h)
	}
	if h.OrderSyncLastDurationMs != 60 || h.OrderSyncConsecutiveFailures != 1 {
		t.Fatalf("同步失败计数错误：%+v", h)
	}
	if h.OrderSyncLastError == "" {
		t.Fatal("应记录最近一次同步错误")
	}
	if !h.StaleMarketData || h.MarketDataAgeMs != 900000 {
		t.Fatalf("行情年龄指标错误：%+v", h)
	}
	if h.ProtectionTracked != 3 || h.ProtectedPositions != 1 || h.UnprotectedPositions != 2 {
		t.Fatalf("保护覆盖指标错误：%+v", h)
	}
	if h.OpenOrders != 3 || h.OldestOpenOrderAgeMs != 42000 {
		t.Fatalf("未完结订单指标错误：%+v", h)
	}
	if h.AIConsecutiveFailures != 2 || !h.SafeMode {
		t.Fatalf("AI 失败指标错误：%+v", h)
	}
}

func TestRegistrySyncSuccessResetsFailureCounter(t *testing.T) {
	r := NewRegistry()
	r.RecordOrderSync("tr-1", 10, errors.New("boom"))
	r.RecordOrderSync("tr-1", 10, errors.New("boom"))
	r.RecordOrderSync("tr-1", 10, nil)

	h, ok := r.Get("tr-1")
	if !ok {
		t.Fatal("应能取到 tr-1 指标")
	}
	if h.OrderSyncConsecutiveFailures != 0 {
		t.Fatalf("成功后应清零连续失败计数，实际 %d", h.OrderSyncConsecutiveFailures)
	}
	if h.OrderSyncLastError != "" {
		t.Fatalf("成功后应清空最近错误，实际 %q", h.OrderSyncLastError)
	}
	if h.OrderSyncLastOKAt == "" {
		t.Fatal("成功后应记录最近成功时间")
	}
}

func TestRegistrySnapshotSortedAndIsolated(t *testing.T) {
	r := NewRegistry()
	r.RecordCycle("tr-b", "", time.Now(), 1, true)
	r.RecordCycle("tr-a", "", time.Now(), 1, true)

	snap := r.Snapshot()
	if len(snap) != 2 || snap[0].TraderID != "tr-a" || snap[1].TraderID != "tr-b" {
		t.Fatalf("快照应按交易员 ID 排序：%+v", snap)
	}
	// 返回的是副本：外部修改不应影响注册表。
	snap[0].LastCycleDurationMs = 999999
	again, _ := r.Get("tr-a")
	if again.LastCycleDurationMs != 1 {
		t.Fatalf("快照必须是副本，实际被修改为 %d", again.LastCycleDurationMs)
	}
}
