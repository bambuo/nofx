package syncloop

import (
	"context"
	"testing"
	"time"

	"nofx/trader/types"
)

type syncObservation struct {
	traderID string
	err      error
}

type recordingSyncObserver struct {
	types.NoopRuntimeObserver
	observed chan syncObservation
}

func (o *recordingSyncObserver) RecordOrderSync(traderID string, _ int64, err error) {
	o.observed <- syncObservation{traderID: traderID, err: err}
}

func TestRunContextObservedNotifiesContextObserver(t *testing.T) {
	observer := &recordingSyncObserver{observed: make(chan syncObservation, 8)}
	ctx, cancel := context.WithCancel(context.Background())
	ctx = types.WithRuntimeObserver(ctx, observer)

	finished := make(chan error, 1)
	go func() {
		finished <- RunContextObserved(ctx, 5*time.Millisecond, "test", "tr-sync", func(context.Context) error {
			return nil
		})
	}()

	select {
	case got := <-observer.observed:
		if got.traderID != "tr-sync" || got.err != nil {
			t.Fatalf("同步观察者记录错误：%+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("同步循环未通知注入的观察者")
	}

	cancel()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatalf("取消后应优雅返回：%v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("RunContextObserved 未退出")
	}
}
