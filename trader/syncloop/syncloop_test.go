package syncloop

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestRunContextCancelsInFlightSyncAndCanBeAwaited(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	observedCancel := make(chan struct{})
	finished := make(chan error, 1)
	go func() {
		finished <- RunContext(ctx, 5*time.Millisecond, "test", func(syncCtx context.Context) error {
			close(started)
			<-syncCtx.Done()
			close(observedCancel)
			return syncCtx.Err()
		})
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("同步函数未启动")
	}
	cancel()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatalf("取消后的同步循环应优雅返回 nil：%v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("RunContext 未等待同步函数退出")
	}
	select {
	case <-observedCancel:
	default:
		t.Fatal("同步函数未观察到 context 取消")
	}
}

func TestRunStopsWhenStopChannelCloses(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var calls atomic.Int64
	finished := make(chan error, 1)
	go func() {
		finished <- RunContext(ctx, 5*time.Millisecond, "test", func(context.Context) error {
			calls.Add(1)
			return nil
		})
	}()

	// 让循环运行几次后停止。
	time.Sleep(30 * time.Millisecond)
	cancel()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("RunContext did not return after cancellation")
	}
	after := calls.Load()
	if after == 0 {
		t.Fatal("sync function never ran")
	}

	// 停止后不再调用。
	time.Sleep(40 * time.Millisecond)
	if calls.Load() != after {
		t.Fatalf("sync kept running after stop: %d -> %d", after, calls.Load())
	}
}

func TestRunBacksOffOnConsecutiveFailures(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var calls atomic.Int64
	finished := make(chan error, 1)
	go func() {
		finished <- RunContext(ctx, 10*time.Millisecond, "test", func(context.Context) error {
			calls.Add(1)
			return errors.New("API returned status 429")
		})
	}()

	// 基础间隔为 10ms 且使用指数退避（10、20、40、80……）时，
	// 100ms 内最多约 4 次失败尝试。如果没有退避，则会有
	// 约 10 次。
	time.Sleep(100 * time.Millisecond)
	got := calls.Load()
	if got == 0 {
		t.Fatal("sync function never ran")
	}
	if got > 5 {
		t.Fatalf("expected backoff to throttle failing sync, got %d calls in 100ms", got)
	}
	cancel()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("RunContext did not return after cancellation")
	}
}

func TestRunRecoversIntervalAfterSuccess(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var calls atomic.Int64
	finished := make(chan error, 1)
	// 失败两次，之后一直成功。
	go func() {
		finished <- RunContext(ctx, 5*time.Millisecond, "test", func(context.Context) error {
			n := calls.Add(1)
			if n <= 2 {
				return errors.New("transient")
			}
			return nil
		})
	}()

	// 在 5ms 和 15ms 失败（退避 10ms），约 35ms 成功（退避 20ms），
	// 然后间隔重置为 5ms —— 到 150ms 时已有足够多的成功运行。
	time.Sleep(150 * time.Millisecond)
	if got := calls.Load(); got < 8 {
		t.Fatalf("expected interval to reset after success, got only %d calls", got)
	}
	cancel()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("RunContext did not return after cancellation")
	}
}
