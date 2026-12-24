// safe 包提供用于 goroutine 的 panic 恢复包装器。
// 任意裸 goroutine 中的 panic 都会导致整个进程崩溃。
// 在长时间运行或关键路径中，应使用 safe.Go 代替 `go func()`。
package safe

import (
	"fmt"
	"nofx/logger"
	"runtime/debug"
)

// Go 在新的 goroutine 中启动 fn，并自动恢复 panic。
// 如果 fn 发生 panic，会记录 panic 及堆栈跟踪，但进程
// 会继续运行。可选的 onPanic 回调会接收恢复出的值。
func Go(fn func(), onPanic ...func(recovered any)) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				stack := string(debug.Stack())
				logger.Errorf("🔥 goroutine panic recovered: %v\n%s", r, stack)

				for _, cb := range onPanic {
					func() {
						defer func() {
							if r2 := recover(); r2 != nil {
								logger.Errorf("🔥 onPanic callback itself panicked: %v", r2)
							}
						}()
						cb(r)
					}()
				}
			}
		}()
		fn()
	}()
}

// GoNamed 与 Go 类似，但会为日志添加可读名称标签。
func GoNamed(name string, fn func(), onPanic ...func(recovered any)) {
	Go(func() {
		fn()
	}, append([]func(any){
		func(r any) {
			logger.Errorf("🔥 [%s] goroutine panicked: %v", name, r)
		},
	}, onPanic...)...)
}

// Must 将 panic 转换为 error。适用于希望在 goroutine 中
// 按调用方恢复流程将 panic 当作错误处理的场景。
func Must(fn func()) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v\n%s", r, debug.Stack())
		}
	}()
	fn()
	return nil
}
