// Package realtime 提供交易数据的实时推送基础设施。
// 数据一致性仍以 REST 查询为准：事件只加速前端感知，丢失不致错误。
package realtime

import "sync"

// Channel 是可订阅的数据域。
type Channel string

const (
	ChannelPositions Channel = "positions"
	ChannelOrders    Channel = "orders"
	ChannelDecisions Channel = "decisions"
	ChannelEquity    Channel = "equity"
)

// ValidChannels 返回全部合法频道。
func ValidChannels() []Channel {
	return []Channel{ChannelPositions, ChannelOrders, ChannelDecisions, ChannelEquity}
}

func ValidChannel(c Channel) bool {
	switch c {
	case ChannelPositions, ChannelOrders, ChannelDecisions, ChannelEquity:
		return true
	}
	return false
}

// Event 是一次数据变化信号，只携带路由键，不携带载荷。
type Event struct {
	TraderID string
	Domain   Channel
}

// sink 是由服务端安装的事件出口；nil 时 Emit 为无操作，
// 保证存储层写入路径在推送未启用时零开销、零耦合。
var (
	sinkMu sync.RWMutex
	sink   func(Event)
)

// SetSink 安装事件出口；传 nil 可卸载。
func SetSink(fn func(Event)) {
	sinkMu.Lock()
	defer sinkMu.Unlock()
	sink = fn
}

// Emit 发出一个数据变化信号。未安装出口时为无操作。
func Emit(ev Event) {
	sinkMu.RLock()
	fn := sink
	sinkMu.RUnlock()
	if fn != nil {
		fn(ev)
	}
}
