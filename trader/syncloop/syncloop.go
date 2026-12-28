// syncloop 包运行后台交易所订单同步循环，共享统一
// 生命周期：所属交易员停止时循环停止，连续
// 失败按指数退避，使触发限流的交易所（HTTP 429）
// 不会以全速被反复请求。
package syncloop

import (
	"context"
	"time"

	"nofx/logger"
	"nofx/trader/types"
)

// maxBackoff 限制失败退避上限，使恢复后的交易所最迟
// 最迟几分钟内恢复同步。
const maxBackoff = 5 * time.Minute

// RunContext 阻塞运行同步循环，直到 ctx 取消。每次连续失败后等待时间翻倍
// （上限为 maxBackoff）；首次成功后重置为基础间隔。调用方负责在 WaitGroup
// 或 errgroup 中跟踪本函数，因而停机时可以确认同步协程已经退出。
func RunContext(ctx context.Context, interval time.Duration, name string, syncFn func(context.Context) error) error {
	return RunContextObserved(ctx, interval, name, "", syncFn)
}

// RunContextObserved 与 RunContext 行为一致，另外把每轮同步的耗时与结果
// 写入 context 中注入的运行时观察者（traderID 为空或未注入时不记录）。
// 这是全部交易所适配器订单同步的统一入口，因此单点埋点即可覆盖所有场所。
func RunContextObserved(ctx context.Context, interval time.Duration, name, traderID string, syncFn func(context.Context) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if interval <= 0 {
		interval = 30 * time.Second
	}
	observer := types.RuntimeObserverFromContext(ctx)
	logger.Infof("🔄 %s 订单同步已启动（间隔：%v）", name, interval)
	wait := interval
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			logger.Infof("⏹ %s 订单同步已停止", name)
			return nil
		case <-timer.C:
			start := time.Now()
			err := syncFn(ctx)
			if traderID != "" && observer != nil && ctx.Err() == nil {
				// ctx 已取消说明是停机而非同步失败，不计入失败计数。
				observer.RecordOrderSync(traderID, time.Since(start).Milliseconds(), err)
			}
			if err != nil {
				if ctx.Err() != nil {
					logger.Infof("⏹ %s 订单同步已停止", name)
					return nil
				}
				wait *= 2
				if wait > maxBackoff {
					wait = maxBackoff
				}
				logger.Infof("⚠️ %s 订单同步失败：%v（退避中，下次尝试将在 %v 后）", name, err, wait)
			} else {
				wait = interval
			}
			timer.Reset(wait)
		}
	}
}
