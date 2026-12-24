package trader

import (
	"fmt"
	"nofx/logger"
	"nofx/trader/types"
)

// 为向后兼容重新导出类型
type (
	ClosedPnLRecord   = types.ClosedPnLRecord
	TradeRecord       = types.TradeRecord
	Trader            = types.Trader
	OpenOrder         = types.OpenOrder
	LimitOrderRequest = types.LimitOrderRequest
	LimitOrderResult  = types.LimitOrderResult
	GridTrader        = types.GridTrader
)

// GridTraderAdapter 包装基础 Trader，使其提供 GridTrader 接口
// 当交易所不直接支持限价单时，使用条件单作为回退方案
type GridTraderAdapter struct {
	Trader
}

// NewGridTraderAdapter 为基础 Trader 创建适配器
func NewGridTraderAdapter(t Trader) *GridTraderAdapter {
	return &GridTraderAdapter{Trader: t}
}

// PlaceLimitOrder 使用现有方法模拟限价单
// 交易所不支持原生限价单时，使用条件单模拟
func (a *GridTraderAdapter) PlaceLimitOrder(req *LimitOrderRequest) (*LimitOrderResult, error) {
	// 关键修复：下单前设置杠杆
	if req.Leverage > 0 {
		if err := a.Trader.SetLeverage(req.Symbol, req.Leverage); err != nil {
			logger.Warnf("[Grid] Failed to set leverage %dx: %v", req.Leverage, err)
			// 即使失败也继续，部分交易所不要求显式设置杠杆
		}
	}

	// 使用 SetStopLoss/SetTakeProfit 作为条件限价单
	// 低于现价的买单使用止损机制实现
	// 高于现价的卖单使用止盈机制实现
	var err error
	if req.Side == "BUY" {
		err = a.Trader.SetStopLoss(req.Symbol, "SHORT", req.Quantity, req.Price)
	} else {
		err = a.Trader.SetTakeProfit(req.Symbol, "LONG", req.Quantity, req.Price)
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
	if canceler, ok := a.Trader.(interface {
		CancelOrder(symbol, orderID string) error
	}); ok {
		return canceler.CancelOrder(symbol, orderID)
	}

	// 对于仅支持 CancelAllOrders 的交易所，记录警告日志
	// 这是功能限制：当前无法撤销单笔订单
	logger.Warnf("[Grid] Trader does not support individual order cancellation, "+
		"cannot cancel order %s. Consider using exchange-specific GridTrader implementation.", orderID)

	// 返回错误，避免误撤全部订单
	return fmt.Errorf("individual order cancellation not supported for this exchange")
}

// GetOrderBook 返回空订单簿（基础 Trader 不支持该能力）
func (a *GridTraderAdapter) GetOrderBook(symbol string, depth int) (bids, asks [][]float64, err error) {
	// 不支持该能力，返回空结果
	return nil, nil, nil
}
