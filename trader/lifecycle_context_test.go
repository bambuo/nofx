package trader

import (
	"context"
	"sync"
	"testing"
	"time"

	tradingdomain "nofx/domain/trading"
)

type blockingLifecycleVenue struct {
	tradingdomain.DerivativeVenue
	entered chan struct{}
	exited  chan struct{}
	once    sync.Once
}

func (v *blockingLifecycleVenue) AccountSnapshot(context.Context) (tradingdomain.AccountSnapshot, error) {
	return tradingdomain.AccountSnapshot{}, nil
}

func (v *blockingLifecycleVenue) Positions(ctx context.Context) ([]tradingdomain.PositionSnapshot, error) {
	v.once.Do(func() { close(v.entered) })
	<-ctx.Done()
	close(v.exited)
	return nil, ctx.Err()
}

func TestRunContextStopCancelsCycleAndWaitsForExit(t *testing.T) {
	venue := &blockingLifecycleVenue{entered: make(chan struct{}), exited: make(chan struct{})}
	at := &AutoTrader{
		id: "lifecycle-trader", name: "生命周期测试", exchange: "test",
		config:    AutoTraderConfig{ScanInterval: time.Hour},
		execution: venue,
	}
	runErr := make(chan error, 1)
	go func() { runErr <- at.RunContext(context.Background()) }()

	select {
	case <-venue.entered:
	case <-time.After(time.Second):
		t.Fatal("交易周期未进入交易所调用")
	}

	stopped := make(chan struct{})
	go func() {
		at.Stop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("Stop 未取消并等待交易周期退出")
	}
	select {
	case <-venue.exited:
	default:
		t.Fatal("Stop 返回时周期内的交易所调用尚未观察到 context 取消")
	}
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("优雅停止应返回 nil：%v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("RunContext 未退出")
	}
	at.isRunningMutex.RLock()
	running := at.isRunning
	at.isRunningMutex.RUnlock()
	if running {
		t.Fatal("Stop 返回后 isRunning 仍为 true")
	}
}

func TestStartRegistersCancellationHandleBeforeReturning(t *testing.T) {
	venue := &blockingLifecycleVenue{entered: make(chan struct{}), exited: make(chan struct{})}
	at := &AutoTrader{
		id: "started-trader", name: "启动竞态测试", exchange: "test",
		config:    AutoTraderConfig{ScanInterval: time.Hour},
		execution: venue,
	}
	if err := at.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	// 不等待后台 goroutine 获得调度即可停止；Start 已在返回前登记 cancel 句柄。
	done := make(chan struct{})
	go func() {
		at.Stop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Start 返回后立即 Stop 未能取消并等待后台运行")
	}
}
