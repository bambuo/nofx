package types

import (
	"errors"
	"fmt"
	tradingdomain "nofx/domain/trading"
	"nofx/logger"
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
var ErrProtectionUnsupported = errors.New("exchange does not support protective orders")

// Trader 是应用层使用的强类型交易边界。账户、仓位、订单、保护单、精度与
// 生命周期均使用 domain/trading 值与 context 控制，不再暴露 map。
type Trader interface {
	tradingdomain.ExecutionVenue
}

// LegacyTrader 是各交易所原始 SDK 适配代码使用的旧接口，仅由包内
// ExchangeClient 的 legacyVenue 适配器消费。新调用方不得直接依赖。
type LegacyTrader interface {
	// GetBalance 获取账户余额
	GetBalance() (map[string]any, error)

	// GetPositions 获取全部仓位
	GetPositions() ([]map[string]any, error)

	// OpenLong 开多仓
	OpenLong(symbol string, quantity float64, leverage int) (map[string]any, error)

	// OpenShort 开空仓
	OpenShort(symbol string, quantity float64, leverage int) (map[string]any, error)

	// CloseLong 平多仓（quantity=0 表示全部平仓）
	CloseLong(symbol string, quantity float64) (map[string]any, error)

	// CloseShort 平空仓（quantity=0 表示全部平仓）
	CloseShort(symbol string, quantity float64) (map[string]any, error)

	// SetLeverage 设置杠杆
	SetLeverage(symbol string, leverage int) error

	// SetMarginMode 设置仓位模式（true 为全仓，false 为逐仓）
	SetMarginMode(symbol string, isCrossMargin bool) error

	// GetMarketPrice 获取市场价格
	GetMarketPrice(symbol string) (float64, error)

	// SetStopLoss 设置止损单
	SetStopLoss(symbol string, positionSide string, quantity, stopPrice float64) error

	// SetTakeProfit 设置止盈单
	SetTakeProfit(symbol string, positionSide string, quantity, takeProfitPrice float64) error

	// CancelStopLossOrders 仅撤销止损单（修复调整止损时误删止盈单的问题）
	CancelStopLossOrders(symbol string) error

	// CancelTakeProfitOrders 仅撤销止盈单（修复调整止盈时误删止损单的问题）
	CancelTakeProfitOrders(symbol string) error

	// CancelAllOrders 撤销该交易对象的全部挂单
	CancelAllOrders(symbol string) error

	// CancelStopOrders 撤销该交易对象的止损和止盈单（用于调整保护价位）
	CancelStopOrders(symbol string) error

	// FormatQuantity 按交易所精度格式化数量
	FormatQuantity(symbol string, quantity float64) (string, error)

	// GetOrderStatus 获取订单状态
	// 返回 status（FILLED/NEW/CANCELED）、avgPrice、executedQty 和 commission
	GetOrderStatus(symbol string, orderID string) (map[string]any, error)

	// GetClosedPnL 获取交易所的已平仓盈亏记录
	// startTime：查询起始时间（通常为上次同步时间）
	// limit：最多返回的记录数
	// 返回外部平仓仓位的准确平仓价、手续费和原因
	GetClosedPnL(startTime time.Time, limit int) ([]ClosedPnLRecord, error)

	// GetOpenOrders 获取交易所的未成交挂单
	// 返回尚未成交的止损单、止盈单和限价单
	GetOpenOrders(symbol string) ([]OpenOrder, error)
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

// LimitOrderRequest 表示网格交易限价单请求
type LimitOrderRequest struct {
	Symbol       string  `json:"symbol"`
	Side         string  `json:"side"`          // BUY/SELL
	PositionSide string  `json:"position_side"` // LONG/SHORT（对冲模式）
	Price        float64 `json:"price"`         // 限价
	Quantity     float64 `json:"quantity"`
	Leverage     int     `json:"leverage"`
	PostOnly     bool    `json:"post_only"`   // 仅 maker 订单
	ReduceOnly   bool    `json:"reduce_only"` // 仅减少仓位
	ClientID     string  `json:"client_id"`   // 用于跟踪的客户端订单 ID
}

// LimitOrderResult 表示提交限价单后的结果
type LimitOrderResult struct {
	ClientOrderIndex int64   `json:"client_order_index,omitempty"`
	ExecutedQty      float64 `json:"executed_qty,omitempty"`
	AvgPrice         float64 `json:"avg_price,omitempty"`
	OrderID          string  `json:"order_id"`
	ClientID         string  `json:"client_id"`
	Symbol           string  `json:"symbol"`
	Side             string  `json:"side"`
	PositionSide     string  `json:"position_side"`
	Price            float64 `json:"price"`
	Quantity         float64 `json:"quantity"`
	Status           string  `json:"status"` // 状态：NEW、PARTIALLY_FILLED、FILLED、CANCELED
}

// GridTrader 在 Trader 接口上增加网格交易所需的限价单能力
// 支持网格交易的交易所应实现该接口
type GridTrader interface {
	LegacyTrader

	// PlaceLimitOrder 按指定价格提交限价单
	// 返回订单 ID 和状态
	PlaceLimitOrder(req *LimitOrderRequest) (*LimitOrderResult, error)

	// CancelOrder 按订单 ID 撤销指定订单
	CancelOrder(symbol, orderID string) error

	// GetOrderBook 获取当前订单簿（用于价格校验）
	// 返回最优买价和卖价
	GetOrderBook(symbol string, depth int) (bids, asks [][]float64, err error)
}

// GridTraderAdapter 包装基础 Trader，使其提供 GridTrader 接口
// 当交易所不直接支持限价单时，使用条件单作为回退方案
type GridTraderAdapter struct {
	LegacyTrader
}

// NewGridTraderAdapter 为基础 Trader 创建适配器
func NewGridTraderAdapter(t LegacyTrader) *GridTraderAdapter {
	return &GridTraderAdapter{LegacyTrader: t}
}

// PlaceLimitOrder 使用现有方法模拟限价单
// 交易所不支持原生限价单时，使用条件单模拟
func (a *GridTraderAdapter) PlaceLimitOrder(req *LimitOrderRequest) (*LimitOrderResult, error) {
	// 关键修复：下单前设置杠杆
	if req.Leverage > 0 {
		if err := a.LegacyTrader.SetLeverage(req.Symbol, req.Leverage); err != nil {
			logger.Warnf("[Grid] 设置 %dx 杠杆失败：%v", req.Leverage, err)
			// 即使失败也继续，部分交易所不要求显式设置杠杆
		}
	}

	// 使用 SetStopLoss/SetTakeProfit 作为条件限价单
	// 低于现价的买单使用止损机制实现
	// 高于现价的卖单使用止盈机制实现
	var err error
	if req.Side == "BUY" {
		err = a.LegacyTrader.SetStopLoss(req.Symbol, "SHORT", req.Quantity, req.Price)
	} else {
		err = a.LegacyTrader.SetTakeProfit(req.Symbol, "LONG", req.Quantity, req.Price)
	}
	if err != nil {
		return nil, err
	}
	return &LimitOrderResult{
		OrderID:      req.ClientID,
		ClientID:     req.ClientID,
		Symbol:       req.Symbol,
		Side:         req.Side,
		PositionSide: req.PositionSide,
		Price:        req.Price,
		Quantity:     req.Quantity,
		Status:       "NEW",
	}, nil
}

// CancelOrder 撤销指定订单
func (a *GridTraderAdapter) CancelOrder(symbol, orderID string) error {
	// 如果 Trader 直接支持 CancelOrder，则优先调用
	if canceler, ok := a.LegacyTrader.(interface {
		CancelOrder(symbol, orderID string) error
	}); ok {
		return canceler.CancelOrder(symbol, orderID)
	}

	// 对于仅支持 CancelAllOrders 的交易所，记录警告日志
	// 这是功能限制：当前无法撤销单笔订单
	logger.Warnf("[Grid] 交易员不支持单独撤单， "+
		"无法撤销订单 %s。请考虑使用交易所专用的 GridTrader 实现。", orderID)

	// 返回错误，避免误撤全部订单
	return fmt.Errorf("individual order cancellation not supported for this exchange")
}

// GetOrderBook 返回空订单簿（基础 Trader 不支持该能力）
func (a *GridTraderAdapter) GetOrderBook(symbol string, depth int) (bids, asks [][]float64, err error) {
	// 不支持该能力，返回空结果
	return nil, nil, nil
}
