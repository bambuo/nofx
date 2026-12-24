package syncloop

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestRunStopsWhenStopChannelCloses(t *testing.T) {
	stop := make(chan struct{})
	var calls atomic.Int64

	Run(stop, 5*time.Millisecond, "test", func() error {
		calls.Add(1)
		return nil
	})

	// 让循环运行几次后停止。
	time.Sleep(30 * time.Millisecond)
	close(stop)
	time.Sleep(20 * time.Millisecond)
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
	stop := make(chan struct{})
	defer close(stop)
	var calls atomic.Int64

	Run(stop, 10*time.Millisecond, "test", func() error {
		calls.Add(1)
		return errors.New("API returned status 429")
	})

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
}

func TestRunRecoversIntervalAfterSuccess(t *testing.T) {
	stop := make(chan struct{})
	defer close(stop)
	var calls atomic.Int64

	// 失败两次，之后一直成功。
	Run(stop, 5*time.Millisecond, "test", func() error {
		n := calls.Add(1)
		if n <= 2 {
			return errors.New("transient")
		}
		return nil
	})

	// 在 5ms 和 15ms 失败（退避 10ms），约 35ms 成功（退避 20ms），
	// 然后间隔重置为 5ms —— 到 150ms 时已有足够多的成功运行。
	time.Sleep(150 * time.Millisecond)
	if got := calls.Load(); got < 8 {
		t.Fatalf("expected interval to reset after success, got only %d calls", got)
	}
}
