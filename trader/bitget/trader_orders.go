package bitget

import (
	"encoding/json"
	"fmt"
	"nofx/logger"
	"nofx/trader/types"
	"strconv"
	"strings"
)

// OpenLong 开多仓
func (t *BitgetTrader) OpenLong(symbol string, quantity float64, leverage int) (map[string]any, error) {
	symbol = t.convertSymbol(symbol)

	// 先撤销旧订单
	if err := t.CancelAllOrders(symbol); err != nil {
		logger.Infof("  ⚠ Failed to cancel old pending orders (may not have any): %v", err)
	}

	// 设置杠杆
	if err := t.SetLeverage(symbol, leverage); err != nil {
		logger.Infof("  ⚠️ Failed to set leverage: %v", err)
	}

	// 格式化数量
	qtyStr, _ := t.FormatQuantity(symbol, quantity)

	body := map[string]any{
		"symbol":      symbol,
		"productType": "USDT-FUTURES",
		"marginMode":  "crossed",
		"marginCoin":  "USDT",
		"side":        "buy",
		"orderType":   "market",
		"size":        qtyStr,
		"clientOid":   genBitgetClientOid(),
	}

	logger.Infof("  📊 Bitget OpenLong: symbol=%s, qty=%s, leverage=%d", symbol, qtyStr, leverage)

	data, err := t.doRequest("POST", bitgetOrderPath, body)
	if err != nil {
		return nil, fmt.Errorf("failed to open long position: %w", err)
	}

	var order struct {
		OrderId   string `json:"orderId"`
		ClientOid string `json:"clientOid"`
	}

	if err := json.Unmarshal(data, &order); err != nil {
		return nil, fmt.Errorf("failed to parse order response: %w", err)
	}

	// 清除缓存
	t.clearCache()

	logger.Infof("✓ Bitget opened long position successfully: %s", symbol)

	return acceptedOpenResult(order.OrderId, symbol, qtyStr)
}

// OpenShort 开空仓
func (t *BitgetTrader) OpenShort(symbol string, quantity float64, leverage int) (map[string]any, error) {
	symbol = t.convertSymbol(symbol)

	// 先撤销旧订单
	if err := t.CancelAllOrders(symbol); err != nil {
		logger.Infof("  ⚠ Failed to cancel old pending orders (may not have any): %v", err)
	}

	// 设置杠杆
	if err := t.SetLeverage(symbol, leverage); err != nil {
		logger.Infof("  ⚠️ Failed to set leverage: %v", err)
	}

	// 格式化数量
	qtyStr, _ := t.FormatQuantity(symbol, quantity)

	body := map[string]any{
		"symbol":      symbol,
		"productType": "USDT-FUTURES",
		"marginMode":  "crossed",
		"marginCoin":  "USDT",
		"side":        "sell",
		"orderType":   "market",
		"size":        qtyStr,
		"clientOid":   genBitgetClientOid(),
	}

	logger.Infof("  📊 Bitget OpenShort: symbol=%s, qty=%s, leverage=%d", symbol, qtyStr, leverage)

	data, err := t.doRequest("POST", bitgetOrderPath, body)
	if err != nil {
		return nil, fmt.Errorf("failed to open short position: %w", err)
	}

	var order struct {
		OrderId   string `json:"orderId"`
		ClientOid string `json:"clientOid"`
	}

	if err := json.Unmarshal(data, &order); err != nil {
		return nil, fmt.Errorf("failed to parse order response: %w", err)
	}

	// 清除缓存
	t.clearCache()

	logger.Infof("✓ Bitget opened short position successfully: %s", symbol)

	return acceptedOpenResult(order.OrderId, symbol, qtyStr)
}

// CloseLong 平多仓
func (t *BitgetTrader) CloseLong(symbol string, quantity float64) (map[string]any, error) {
	symbol = t.convertSymbol(symbol)

	// 如果数量为 0，则获取当前仓位
	if quantity == 0 {
		positions, err := t.GetPositions()
		if err != nil {
			return nil, err
		}
		for _, pos := range positions {
			if pos["symbol"] == symbol && pos["side"] == "long" {
				quantity = pos["positionAmt"].(float64)
				break
			}
		}
		if quantity == 0 {
			return nil, fmt.Errorf("long position not found for %s", symbol)
		}
	}

	// 格式化数量
	qtyStr, _ := t.FormatQuantity(symbol, quantity)

	body := map[string]any{
		"symbol":      symbol,
		"productType": "USDT-FUTURES",
		"marginMode":  "crossed",
		"marginCoin":  "USDT",
		"side":        "sell",
		"orderType":   "market",
		"size":        qtyStr,
		"reduceOnly":  "YES",
		"clientOid":   genBitgetClientOid(),
	}

	logger.Infof("  📊 Bitget CloseLong: symbol=%s, qty=%s", symbol, qtyStr)

	data, err := t.doRequest("POST", bitgetOrderPath, body)
	if err != nil {
		return nil, fmt.Errorf("failed to close long position: %w", err)
	}

	var order struct {
		OrderId string `json:"orderId"`
	}

	if err := json.Unmarshal(data, &order); err != nil {
		return nil, err
	}

	// 清除缓存
	t.clearCache()

	logger.Infof("✓ Bitget closed long position successfully: %s", symbol)

	return map[string]any{
		"orderId": order.OrderId,
		"symbol":  symbol,
		"status":  "FILLED",
	}, nil
}

// CloseShort 平空仓
func (t *BitgetTrader) CloseShort(symbol string, quantity float64) (map[string]any, error) {
	symbol = t.convertSymbol(symbol)

	// 如果数量为 0，则获取当前仓位
	if quantity == 0 {
		positions, err := t.GetPositions()
		if err != nil {
			return nil, err
		}
		for _, pos := range positions {
			if pos["symbol"] == symbol && pos["side"] == "short" {
				quantity = pos["positionAmt"].(float64)
				break
			}
		}
		if quantity == 0 {
			return nil, fmt.Errorf("short position not found for %s", symbol)
		}
	}

	// 确保数量为正数
	if quantity < 0 {
		quantity = -quantity
	}

	// 格式化数量
	qtyStr, _ := t.FormatQuantity(symbol, quantity)

	body := map[string]any{
		"symbol":      symbol,
		"productType": "USDT-FUTURES",
		"marginMode":  "crossed",
		"marginCoin":  "USDT",
		"side":        "buy",
		"orderType":   "market",
		"size":        qtyStr,
		"reduceOnly":  "YES",
		"clientOid":   genBitgetClientOid(),
	}

	logger.Infof("  📊 Bitget CloseShort: symbol=%s, qty=%s", symbol, qtyStr)

	data, err := t.doRequest("POST", bitgetOrderPath, body)
	if err != nil {
		return nil, fmt.Errorf("failed to close short position: %w", err)
	}

	var order struct {
		OrderId string `json:"orderId"`
	}

	if err := json.Unmarshal(data, &order); err != nil {
		return nil, err
	}

	// 清除缓存
	t.clearCache()

	logger.Infof("✓ Bitget closed short position successfully: %s", symbol)

	return map[string]any{
		"orderId": order.OrderId,
		"symbol":  symbol,
		"status":  "FILLED",
	}, nil
}

// SetStopLoss 设置止损单
func (t *BitgetTrader) SetStopLoss(symbol string, positionSide string, quantity, stopPrice float64) error {
	// Bitget V2 使用计划单设置止损
	symbol = t.convertSymbol(symbol)

	side := "sell"
	holdSide := "long"
	if strings.ToUpper(positionSide) == "SHORT" {
		side = "buy"
		holdSide = "short"
	}

	qtyStr, _ := t.FormatQuantity(symbol, quantity)

	body := map[string]any{
		"planType":     "loss_plan",
		"symbol":       symbol,
		"productType":  "USDT-FUTURES",
		"marginMode":   "crossed",
		"marginCoin":   "USDT",
		"triggerPrice": fmt.Sprintf("%.8f", stopPrice),
		"triggerType":  "mark_price",
		"side":         side,
		"tradeSide":    "close",
		"orderType":    "market",
		"size":         qtyStr,
		"holdSide":     holdSide,
		"clientOid":    genBitgetClientOid(),
	}

	_, err := t.doRequest("POST", "/api/v2/mix/order/place-plan-order", body)
	if err != nil {
		return fmt.Errorf("failed to set stop loss: %w", err)
	}

	logger.Infof("  ✓ [Bitget] Stop loss set: %s @ %.4f", symbol, stopPrice)
	return nil
}

// SetTakeProfit 设置止盈单
func (t *BitgetTrader) SetTakeProfit(symbol string, positionSide string, quantity, takeProfitPrice float64) error {
	// Bitget V2 使用计划单设置止盈
	symbol = t.convertSymbol(symbol)

	side := "sell"
	holdSide := "long"
	if strings.ToUpper(positionSide) == "SHORT" {
		side = "buy"
		holdSide = "short"
	}

	qtyStr, _ := t.FormatQuantity(symbol, quantity)

	body := map[string]any{
		"planType":     "profit_plan",
		"symbol":       symbol,
		"productType":  "USDT-FUTURES",
		"marginMode":   "crossed",
		"marginCoin":   "USDT",
		"triggerPrice": fmt.Sprintf("%.8f", takeProfitPrice),
		"triggerType":  "mark_price",
		"side":         side,
		"tradeSide":    "close",
		"orderType":    "market",
		"size":         qtyStr,
		"holdSide":     holdSide,
		"clientOid":    genBitgetClientOid(),
	}

	_, err := t.doRequest("POST", "/api/v2/mix/order/place-plan-order", body)
	if err != nil {
		return fmt.Errorf("failed to set take profit: %w", err)
	}

	logger.Infof("  ✓ [Bitget] Take profit set: %s @ %.4f", symbol, takeProfitPrice)
	return nil
}

// CancelStopLossOrders 撤销止损单
func (t *BitgetTrader) CancelStopLossOrders(symbol string) error {
	return t.cancelPlanOrders(symbol, "loss_plan")
}

// CancelTakeProfitOrders 撤销止盈单
func (t *BitgetTrader) CancelTakeProfitOrders(symbol string) error {
	return t.cancelPlanOrders(symbol, "profit_plan")
}

// cancelPlanOrders 撤销计划单
func (t *BitgetTrader) cancelPlanOrders(symbol string, planType string) error {
	symbol = t.convertSymbol(symbol)

	// 获取待处理计划单
	params := map[string]any{
		"symbol":      symbol,
		"productType": "USDT-FUTURES",
		"planType":    planType,
	}

	data, err := t.doRequest("GET", "/api/v2/mix/order/orders-plan-pending", params)
	if err != nil {
		return err
	}

	var orders struct {
		EntrustedList []struct {
			OrderId string `json:"orderId"`
		} `json:"entrustedList"`
	}

	if err := json.Unmarshal(data, &orders); err != nil {
		return err
	}

	// 逐一撤销订单
	for _, order := range orders.EntrustedList {
		body := map[string]any{
			"symbol":      symbol,
			"productType": "USDT-FUTURES",
			"marginCoin":  "USDT",
			"orderId":     order.OrderId,
		}
		t.doRequest("POST", "/api/v2/mix/order/cancel-plan-order", body)
	}

	return nil
}

// CancelAllOrders 撤销全部挂单
func (t *BitgetTrader) CancelAllOrders(symbol string) error {
	symbol = t.convertSymbol(symbol)

	// 获取挂单
	params := map[string]any{
		"symbol":      symbol,
		"productType": "USDT-FUTURES",
	}

	data, err := t.doRequest("GET", bitgetPendingPath, params)
	if err != nil {
		return err
	}

	var orders struct {
		EntrustedList []struct {
			OrderId string `json:"orderId"`
		} `json:"entrustedList"`
	}

	if err := json.Unmarshal(data, &orders); err != nil {
		return err
	}

	// 逐一撤销订单
	for _, order := range orders.EntrustedList {
		body := map[string]any{
			"symbol":      symbol,
			"productType": "USDT-FUTURES",
			"marginCoin":  "USDT",
			"orderId":     order.OrderId,
		}
		t.doRequest("POST", bitgetCancelOrderPath, body)
	}

	// 同时撤销计划单
	t.cancelPlanOrders(symbol, "loss_plan")
	t.cancelPlanOrders(symbol, "profit_plan")

	return nil
}

// CancelStopOrders 撤销止损和止盈订单
func (t *BitgetTrader) CancelStopOrders(symbol string) error {
	t.CancelStopLossOrders(symbol)
	t.CancelTakeProfitOrders(symbol)
	return nil
}

// GetOrderStatus 获取订单状态
func (t *BitgetTrader) GetOrderStatus(symbol string, orderID string) (map[string]any, error) {
	symbol = t.convertSymbol(symbol)

	params := map[string]any{
		"symbol":      symbol,
		"productType": "USDT-FUTURES",
		"orderId":     orderID,
	}

	data, err := t.doRequest("GET", "/api/v2/mix/order/detail", params)
	if err != nil {
		return nil, fmt.Errorf("failed to get order status: %w", err)
	}

	var order struct {
		OrderId    string `json:"orderId"`
		State      string `json:"state"`      // 状态：filled、canceled、partially_filled、new
		PriceAvg   string `json:"priceAvg"`   // 平均成交价
		BaseVolume string `json:"baseVolume"` // 已成交数量
		Fee        string `json:"fee"`        // Fee
		Side       string `json:"side"`
		OrderType  string `json:"orderType"`
		CTime      string `json:"cTime"`
		UTime      string `json:"uTime"`
	}

	if err := json.Unmarshal(data, &order); err != nil {
		return nil, err
	}

	avgPrice, _ := strconv.ParseFloat(order.PriceAvg, 64)
	fillQty, _ := strconv.ParseFloat(order.BaseVolume, 64)
	fee, _ := strconv.ParseFloat(order.Fee, 64)
	cTime, _ := strconv.ParseInt(order.CTime, 10, 64)
	uTime, _ := strconv.ParseInt(order.UTime, 10, 64)

	// 状态映射
	statusMap := map[string]string{
		"filled":           "FILLED",
		"new":              "NEW",
		"partially_filled": "PARTIALLY_FILLED",
		"canceled":         "CANCELED",
	}

	status := statusMap[order.State]
	if status == "" {
		status = order.State
	}

	return map[string]any{
		"orderId":     order.OrderId,
		"symbol":      symbol,
		"status":      status,
		"avgPrice":    avgPrice,
		"executedQty": fillQty,
		"side":        order.Side,
		"type":        order.OrderType,
		"time":        cTime,
		"updateTime":  uTime,
		"commission":  -fee,
	}, nil
}

// GetOpenOrders 获取指定交易对象的全部挂单
func (t *BitgetTrader) GetOpenOrders(symbol string) ([]types.OpenOrder, error) {
	symbol = t.convertSymbol(symbol)
	var result []types.OpenOrder

	// 1. 获取待处理限价单
	params := map[string]any{
		"symbol":      symbol,
		"productType": "USDT-FUTURES",
	}

	data, err := t.doRequest("GET", bitgetPendingPath, params)
	if err != nil {
		logger.Warnf("[Bitget] Failed to get pending orders: %v", err)
	}
	if err == nil && data != nil {
		var orders struct {
			EntrustedList []struct {
				OrderId   string `json:"orderId"`
				Symbol    string `json:"symbol"`
				Side      string `json:"side"`      // buy/sell
				TradeSide string `json:"tradeSide"` // open/close
				PosSide   string `json:"posSide"`   // long/short
				OrderType string `json:"orderType"` // limit/market
				Price     string `json:"price"`
				Size      string `json:"size"`
				State     string `json:"state"`
			} `json:"entrustedList"`
		}
		if err := json.Unmarshal(data, &orders); err == nil {
			for _, order := range orders.EntrustedList {
				price, _ := strconv.ParseFloat(order.Price, 64)
				quantity, _ := strconv.ParseFloat(order.Size, 64)

				// 将 side 转换为标准格式
				side := strings.ToUpper(order.Side)
				positionSide := strings.ToUpper(order.PosSide)

				result = append(result, types.OpenOrder{
					OrderID:      order.OrderId,
					Symbol:       symbol,
					Side:         side,
					PositionSide: positionSide,
					Type:         strings.ToUpper(order.OrderType),
					Price:        price,
					StopPrice:    0,
					Quantity:     quantity,
					Status:       "NEW",
				})
			}
		}
	}

	// 2. 获取待处理计划单（止损/止盈）
	// Bitget V2 API 需要 planType 参数：SL/TP 单使用 profit_loss
	planParams := map[string]any{
		"productType": "USDT-FUTURES",
		"planType":    "profit_loss",
	}

	planData, err := t.doRequest("GET", "/api/v2/mix/order/orders-plan-pending", planParams)
	if err != nil {
		logger.Warnf("[Bitget] Failed to get plan orders: %v", err)
	}
	if err == nil && planData != nil {
		var planOrders struct {
			EntrustedList []struct {
				OrderId                 string `json:"orderId"`
				Symbol                  string `json:"symbol"`
				Side                    string `json:"side"`
				PosSide                 string `json:"posSide"`
				PlanType                string `json:"planType"` // 取值：pos_loss、pos_profit
				TriggerPrice            string `json:"triggerPrice"`
				StopLossTriggerPrice    string `json:"stopLossTriggerPrice"`
				StopSurplusTriggerPrice string `json:"stopSurplusTriggerPrice"`
				Size                    string `json:"size"`
				PlanStatus              string `json:"planStatus"`
			} `json:"entrustedList"`
		}
		if err := json.Unmarshal(planData, &planOrders); err == nil {
			for _, order := range planOrders.EntrustedList {
				// 如果指定了交易对象则进行过滤
				if symbol != "" && order.Symbol != symbol {
					continue
				}

				// 根据计划类型确定触发价
				var triggerPrice float64
				orderType := "STOP_MARKET"

				if order.PlanType == "pos_profit" {
					// 止盈单
					orderType = "TAKE_PROFIT_MARKET"
					if order.StopSurplusTriggerPrice != "" {
						triggerPrice, _ = strconv.ParseFloat(order.StopSurplusTriggerPrice, 64)
					} else {
						triggerPrice, _ = strconv.ParseFloat(order.TriggerPrice, 64)
					}
				} else {
					// 止损单（pos_loss）
					if order.StopLossTriggerPrice != "" {
						triggerPrice, _ = strconv.ParseFloat(order.StopLossTriggerPrice, 64)
					} else {
						triggerPrice, _ = strconv.ParseFloat(order.TriggerPrice, 64)
					}
				}

				quantity, _ := strconv.ParseFloat(order.Size, 64)
				side := strings.ToUpper(order.Side)
				positionSide := strings.ToUpper(order.PosSide)

				result = append(result, types.OpenOrder{
					OrderID:      order.OrderId,
					Symbol:       order.Symbol,
					Side:         side,
					PositionSide: positionSide,
					Type:         orderType,
					Price:        0,
					StopPrice:    triggerPrice,
					Quantity:     quantity,
					Status:       "NEW",
				})
			}
		}
	}

	logger.Infof("✓ BITGET GetOpenOrders: found %d open orders for %s", len(result), symbol)
	return result, nil
}

// PlaceLimitOrder 为网格交易提交限价单
// 实现 GridTrader 接口
func (t *BitgetTrader) PlaceLimitOrder(req *types.LimitOrderRequest) (*types.LimitOrderResult, error) {
	symbol := t.convertSymbol(req.Symbol)

	// 如果指定了杠杆则进行设置
	if req.Leverage > 0 {
		if err := t.SetLeverage(symbol, req.Leverage); err != nil {
			logger.Warnf("[Bitget] Failed to set leverage: %v", err)
		}
	}

	// 格式化数量
	qtyStr, _ := t.FormatQuantity(symbol, req.Quantity)

	// 判断方向
	side := "buy"
	if req.Side == "SELL" {
		side = "sell"
	}

	body := map[string]any{
		"symbol":      symbol,
		"productType": "USDT-FUTURES",
		"marginMode":  "crossed",
		"marginCoin":  "USDT",
		"side":        side,
		"orderType":   "limit",
		"size":        qtyStr,
		"price":       fmt.Sprintf("%.8f", req.Price),
		"force":       "GTC", // 撤销前有效（Good Till Cancel）
		"clientOid":   genBitgetClientOid(),
	}

	// 如果指定了只减仓则添加对应标记
	if req.ReduceOnly {
		body["reduceOnly"] = "YES"
	}

	logger.Infof("[Bitget] PlaceLimitOrder: %s %s @ %.4f, qty=%s", symbol, side, req.Price, qtyStr)

	data, err := t.doRequest("POST", bitgetOrderPath, body)
	if err != nil {
		return nil, fmt.Errorf("failed to place limit order: %w", err)
	}

	var order struct {
		OrderId   string `json:"orderId"`
		ClientOid string `json:"clientOid"`
	}

	if err := json.Unmarshal(data, &order); err != nil {
		return nil, fmt.Errorf("failed to parse order response: %w", err)
	}

	logger.Infof("✓ [Bitget] Limit order placed: %s %s @ %.4f, orderID=%s",
		symbol, side, req.Price, order.OrderId)

	return &types.LimitOrderResult{
		OrderID:      order.OrderId,
		ClientID:     order.ClientOid,
		Symbol:       req.Symbol,
		Side:         req.Side,
		PositionSide: req.PositionSide,
		Price:        req.Price,
		Quantity:     req.Quantity,
		Status:       "NEW",
	}, nil
}

// CancelOrder 按订单 ID 撤销指定订单
// 实现 GridTrader 接口
func (t *BitgetTrader) CancelOrder(symbol, orderID string) error {
	symbol = t.convertSymbol(symbol)

	body := map[string]any{
		"symbol":      symbol,
		"productType": "USDT-FUTURES",
		"orderId":     orderID,
	}

	_, err := t.doRequest("POST", "/api/v2/mix/order/cancel-order", body)
	if err != nil {
		return fmt.Errorf("failed to cancel order: %w", err)
	}

	logger.Infof("✓ [Bitget] Order cancelled: %s %s", symbol, orderID)
	return nil
}
