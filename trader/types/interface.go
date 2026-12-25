package types

import (
	tradingdomain "nofx/domain/trading"
	"time"
)

// ClosedPnLRecord 表示交易所返回的单条已平仓记录
type ClosedPnLRecord struct {
	Symbol      string    // 交易对（例如 "BTCUSDT"）
	Side        string    // "long" 或 "short"
	EntryPrice  float64   // 入场价
	ExitPrice   float64   // 平仓价
	Quantity    float64   // 仓位数量
	RealizedPnL float64   // 已实现盈亏
	Fee         float64   // 交易手续费/佣金
	Leverage    int       // 使用的杠杆
	EntryTime   time.Time // 仓位开仓时间
	ExitTime    time.Time // 仓位平仓时间
	OrderID     string    // 平仓订单 ID
	CloseType   string    // 平仓原因："manual"、"stop_loss"、"take_profit"、"liquidation"、"unknown"
	ExchangeID  string    // 交易所专用仓位 ID
}

// TradeRecord 表示交易所返回的单条成交记录
// 用于通过统一算法重建仓位历史
type TradeRecord struct {
	TradeID      string    // 交易所提供的唯一成交 ID
	Symbol       string    // 交易对（例如 "BTCUSDT"）
	Side         string    // "BUY" 或 "SELL"
	PositionSide string    // "LONG"、"SHORT" 或 "BOTH"（单向模式）
	OrderAction  string    // "open_long"、"open_short"、"close_long"、"close_short"（来自交易所 Dir 字段）
	Price        float64   // 执行价格
	Quantity     float64   // 成交数量
	RealizedPnL  float64   // 已实现 PnL（平仓成交非零）
	Fee          float64   // 交易手续费/佣金
	Time         time.Time // 成交执行时间
}

// ErrProtectionUnsupported 标记不支持在交易所侧提交止损单的交易所。
var ErrProtectionUnsupported = tradingdomain.ErrProtectionUnsupported

// Trader 是应用层使用的强类型交易边界。账户、仓位、订单、保护单、精度与
// 生命周期均使用 domain/trading 值与 context 控制，不再暴露 map。
type Trader interface {
	tradingdomain.ExecutionVenue
}

// OpenOrder 表示交易所中的挂单
type OpenOrder struct {
	OrderID      string  `json:"order_id"`
	Symbol       string  `json:"symbol"`
	Side         string  `json:"side"`          // BUY/SELL
	PositionSide string  `json:"position_side"` // LONG/SHORT
	Type         string  `json:"type"`          // LIMIT/STOP_MARKET/TAKE_PROFIT_MARKET
	Price        float64 `json:"price"`         // 订单价格（用于限价单）
	StopPrice    float64 `json:"stop_price"`    // 触发价格（用于条件单）
	Quantity     float64 `json:"quantity"`
	Status       string  `json:"status"` // NEW
}
