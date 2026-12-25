package trader

import (
	"context"
	"time"
)

// sleepWithTraderContext 是可取消的等待原语，避免交易循环在 Stop 后仍睡满退避或轮询间隔。
func sleepWithTraderContext(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return contextErr(ctx)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func contextErr(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
		return nil
	}
}
