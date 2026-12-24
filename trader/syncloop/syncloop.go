// syncloop 包运行后台交易所订单同步循环，共享统一
// 生命周期：所属交易员停止时循环停止，连续
// 失败按指数退避，使触发限流的交易所（HTTP 429）
// 不会以全速被反复请求。
package syncloop

import (
	"time"

	"nofx/logger"
)

// maxBackoff 限制失败退避上限，使恢复后的交易所最迟
// 最迟几分钟内恢复同步。
const maxBackoff = 5 * time.Minute

// Run 启动后台循环，以给定间隔调用 syncFn，直到
// stop 关闭。每次连续失败后等待时间翻倍（上限为
// maxBackoff）；首次成功后重置为基础间隔。
func Run(stop <-chan struct{}, interval time.Duration, name string, syncFn func() error) {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	go func() {
		wait := interval
		timer := time.NewTimer(wait)
		defer timer.Stop()
		for {
			select {
			case <-stop:
				logger.Infof("⏹ %s order sync stopped", name)
				return
			case <-timer.C:
				if err := syncFn(); err != nil {
					wait *= 2
					if wait > maxBackoff {
						wait = maxBackoff
					}
					logger.Infof("⚠️ %s order sync failed: %v (backing off, next attempt in %v)", name, err, wait)
				} else {
					wait = interval
				}
				timer.Reset(wait)
			}
		}
	}()
	logger.Infof("🔄 %s order sync started (interval: %v)", name, interval)
}
