package trader

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"nofx/kernel"
	"nofx/store"
	trailertypes "nofx/trader/types"
)

type cycleObservation struct {
	traderID, traderName string
	startedAt            time.Time
	durationMs           int64
	success              bool
}

type recordingObserver struct {
	trailertypes.NoopRuntimeObserver
	mu         sync.Mutex
	cycles     []cycleObservation
	aiFailures []int
	aiSuccess  []bool
	orderSyncs []error
	coverage   [][3]int
	openOrders [][2]int
	emitted    []string
}

func (r *recordingObserver) RecordCycle(traderID, traderName string, startedAt time.Time, durationMs int64, success bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cycles = append(r.cycles, cycleObservation{traderID, traderName, startedAt, durationMs, success})
}

func (r *recordingObserver) RecordAISuccess(_ string, safeMode bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.aiSuccess = append(r.aiSuccess, safeMode)
}

func (r *recordingObserver) RecordAIFailure(_ string, failures int, _ bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.aiFailures = append(r.aiFailures, failures)
}

func (r *recordingObserver) RecordOrderSync(_ string, _ int64, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.orderSyncs = append(r.orderSyncs, err)
}

func (r *recordingObserver) SetProtectionCoverage(_ string, tracked, protected, unprotected int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.coverage = append(r.coverage, [3]int{tracked, protected, unprotected})
}

func (r *recordingObserver) SetOpenOrders(_ string, count int, oldestAgeMs int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.openOrders = append(r.openOrders, [2]int{count, int(oldestAgeMs)})
}

func (r *recordingObserver) EmitEquity(traderID string) {
	r.recordEmit("equity:" + traderID)
}

func (r *recordingObserver) EmitDecisions(traderID string) {
	r.recordEmit("decisions:" + traderID)
}

func (r *recordingObserver) EmitOrders(traderID string) {
	r.recordEmit("orders:" + traderID)
}

func (r *recordingObserver) EmitPositions(traderID string) {
	r.recordEmit("positions:" + traderID)
}

func (r *recordingObserver) recordEmit(event string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.emitted = append(r.emitted, event)
}

func (r *recordingObserver) emittedSnapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.emitted))
	copy(out, r.emitted)
	return out
}

func clearDefaultObserver(t *testing.T) {
	t.Helper()
	SetDefaultObserver(nil)
	t.Cleanup(func() { SetDefaultObserver(nil) })
}

func TestTraderPersistenceObservesEquityAndDecisionEvents(t *testing.T) {
	clearDefaultObserver(t)
	st, err := store.New(filepath.Join(t.TempDir(), "observer.db"))
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	observer := &recordingObserver{}
	at := &AutoTrader{id: "tr-obs", name: "观察者测试", store: st}
	at.SetObserver(observer)

	at.saveEquitySnapshot(&kernel.Context{Account: kernel.AccountInfo{TotalEquity: 1234.5}})
	if err := at.saveDecision(&store.DecisionRecord{Success: true}); err != nil {
		t.Fatalf("saveDecision: %v", err)
	}
	at.saveGridDecisionRecord(&kernel.FullDecision{})

	got := observer.emittedSnapshot()
	want := []string{"equity:tr-obs", "decisions:tr-obs", "decisions:tr-obs"}
	if len(got) != len(want) {
		t.Fatalf("事件序列长度错误：期望 %v，实际 %v", want, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("第 %d 个事件错误：期望 %q，实际 %q", i, want[i], got[i])
		}
	}

	observer.mu.Lock()
	defer observer.mu.Unlock()
	if len(observer.cycles) != 1 || observer.cycles[0].traderID != "tr-obs" ||
		observer.cycles[0].traderName != "观察者测试" || !observer.cycles[0].success {
		t.Fatalf("周期指标记录错误：%+v", observer.cycles)
	}
}

func TestCollectRuntimeHealthMetricsUsesObserver(t *testing.T) {
	clearDefaultObserver(t)
	observer := &recordingObserver{}
	at := &AutoTrader{id: "tr-health"}
	at.SetObserver(observer)

	at.collectRuntimeHealthMetrics(&kernel.Context{Account: kernel.AccountInfo{PositionCount: 2}})

	observer.mu.Lock()
	coverage := append([][3]int(nil), observer.coverage...)
	observer.mu.Unlock()
	if len(coverage) != 1 || coverage[0] != [3]int{0, 0, 2} {
		t.Fatalf("保护覆盖指标错误：%+v", coverage)
	}

	// 既未注入观察者也没有默认观察者时应为空操作且不 panic。
	noop := &AutoTrader{id: "tr-noop"}
	noop.collectRuntimeHealthMetrics(nil)
}

type observingSyncVenue struct {
	err         error
	sawObserver bool
}

func (v *observingSyncVenue) SyncOrdersOnce(context.Context, string, string, string, *store.Store) error {
	return v.err
}

func (v *observingSyncVenue) RunOrderSync(ctx context.Context, _, _, _ string, _ *store.Store, _ time.Duration) error {
	v.sawObserver = trailertypes.RuntimeObserverFromContext(ctx) != nil
	return v.err
}

func TestExchangeClientSyncNotifiesObserver(t *testing.T) {
	clearDefaultObserver(t)
	observer := &recordingObserver{}
	venue := &observingSyncVenue{}
	client := NewExchangeClient(venue, "indodax")
	client.SetObserver(observer)

	if err := client.SyncOrdersOnce(context.Background(), "tr-sync", "ex-1", "indodax", nil); err != nil {
		t.Fatalf("SyncOrdersOnce: %v", err)
	}
	if got := observer.emittedSnapshot(); len(got) != 2 || got[0] != "orders:tr-sync" || got[1] != "positions:tr-sync" {
		t.Fatalf("同步成功应发出订单/仓位事件：%v", got)
	}
	observer.mu.Lock()
	if len(observer.orderSyncs) != 1 || observer.orderSyncs[0] != nil {
		t.Fatalf("同步指标记录错误：%v", observer.orderSyncs)
	}
	observer.orderSyncs = nil
	observer.emitted = nil
	observer.mu.Unlock()

	venue.err = errors.New("sync failed")
	if err := client.SyncOrdersOnce(context.Background(), "tr-sync", "ex-1", "indodax", nil); err == nil {
		t.Fatal("应返回同步错误")
	}
	if got := observer.emittedSnapshot(); len(got) != 0 {
		t.Fatalf("同步失败不应发出变化事件：%v", got)
	}
	observer.mu.Lock()
	if len(observer.orderSyncs) != 1 || !errors.Is(observer.orderSyncs[0], venue.err) {
		t.Fatalf("应记录同步失败指标：%v", observer.orderSyncs)
	}
	observer.mu.Unlock()

	// RunOrderSync 应把观察者放入 context 供 syncloop 读取，并在结束后发出事件。
	venue.err = nil
	venue.sawObserver = false
	if err := client.RunOrderSync(context.Background(), "tr-run", "ex-1", "indodax", nil, time.Second); err != nil {
		t.Fatalf("RunOrderSync: %v", err)
	}
	if !venue.sawObserver {
		t.Fatal("RunOrderSync 未将观察者写入 context")
	}
	if got := observer.emittedSnapshot(); len(got) != 2 || got[0] != "orders:tr-run" || got[1] != "positions:tr-run" {
		t.Fatalf("同步循环结束应发出订单/仓位事件：%v", got)
	}
}

func TestDefaultObserverFallbackAndOverride(t *testing.T) {
	clearDefaultObserver(t)
	defaultObs := &recordingObserver{}
	overrideObs := &recordingObserver{}
	SetDefaultObserver(defaultObs)

	at := &AutoTrader{}
	if got := at.observerOrNil(); got != defaultObs {
		t.Fatalf("未注入实例观察者时应回退默认观察者，实际 %T", got)
	}
	at.SetObserver(overrideObs)
	if got := at.observerOrNil(); got != overrideObs {
		t.Fatalf("实例观察者应优先，实际 %T", got)
	}
	at.SetObserver(nil)
	if got := at.observerOrNil(); got != defaultObs {
		t.Fatalf("清除实例观察者后应回退默认观察者，实际 %T", got)
	}

	client := NewExchangeClient(&observingSyncVenue{}, "indodax")
	if got := client.observerOrNil(); got != defaultObs {
		t.Fatalf("客户端未注入时应回退默认观察者，实际 %T", got)
	}
	client.SetObserver(overrideObs)
	if got := client.observerOrNil(); got != overrideObs {
		t.Fatalf("客户端实例观察者应优先，实际 %T", got)
	}

	// nil 接收者调用不应 panic。
	var nilTrader *AutoTrader
	nilTrader.SetObserver(overrideObs)
	var nilClient *ExchangeClient
	nilClient.SetObserver(overrideObs)
}
