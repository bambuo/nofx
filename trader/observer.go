package trader

import (
	"sync"

	"nofx/trader/types"
)

var (
	defaultObserverMu sync.RWMutex
	defaultObserver   types.RuntimeObserver
)

// SetDefaultObserver 安装未显式注入观察者时使用的默认实现（由 main 装配层调用）。
// 传 nil 可卸载；已设置实例级观察者的 AutoTrader/ExchangeClient 优先使用自身实现。
func SetDefaultObserver(observer types.RuntimeObserver) {
	defaultObserverMu.Lock()
	defaultObserver = observer
	defaultObserverMu.Unlock()
}

func currentObserver() types.RuntimeObserver {
	defaultObserverMu.RLock()
	observer := defaultObserver
	defaultObserverMu.RUnlock()
	return observer
}

func (at *AutoTrader) observerOrNil() types.RuntimeObserver {
	if at != nil && at.observer != nil {
		return at.observer
	}
	return currentObserver()
}

// SetObserver 显式注入该交易员实例的运行时观察者。
func (at *AutoTrader) SetObserver(observer types.RuntimeObserver) {
	if at == nil {
		return
	}
	at.observer = observer
}

func (c *ExchangeClient) observerOrNil() types.RuntimeObserver {
	if c != nil && c.observer != nil {
		return c.observer
	}
	return currentObserver()
}

// SetObserver 显式注入该客户端的运行时观察者。
func (c *ExchangeClient) SetObserver(observer types.RuntimeObserver) {
	if c == nil {
		return
	}
	c.observer = observer
}
