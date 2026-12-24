package bybit

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"nofx/logger"
	"nofx/trader/types"
	"strconv"
	"strings"
)

// OpenLong 开多仓
func (t *BybitTrader) OpenLong(symbol string, quantity float64, leverage int) (map[string]any, error) {
	logger.Infof("[Bybit] ===== OpenLong called: symbol=%s, qty=%.6f, leverage=%d =====", symbol, quantity, leverage)

	// 先撤销此 symbol 的所有挂单（清理旧订单）
	if err := t.CancelAllOrders(symbol); err != nil {
		logger.Infof("⚠️ [Bybit] Failed to cancel old pending orders: %v", err)
	}
	// 同时撤销条件单（止损/止盈）—— Bybit 单独维护它们
	if err := t.CancelStopOrders(symbol); err != nil {
		logger.Infof("⚠️ [Bybit] Failed to cancel old stop orders: %v", err)
	}

	// 先设置杠杆
	if err := t.SetLeverage(symbol, leverage); err != nil {
		logger.Infof("⚠️ [Bybit] Failed to set leverage: %v", err)
	}

	// 使用 FormatQuantity 格式化数量
	qtyStr, _ := t.FormatQuantity(symbol, quantity)

	params := map[string]any{
		"category":    "linear",
		"symbol":      symbol,
		"side":        "Buy",
		"orderType":   "Market",
		"qty":         qtyStr,
		"positionIdx": 0, // 单向持仓模式
	}

	logger.Infof("[Bybit] OpenLong placing order: %+v", params)

	result, err := t.client.NewUtaBybitServiceWithParams(params).PlaceOrder(context.Background())
	if err != nil {
		return nil, fmt.Errorf("Bybit open long failed: %w", err)
	}

	// 清除缓存
	t.clearCache()

	return t.parseOpenOrderResult(result, qtyStr)
}

// OpenShort 开空仓
func (t *BybitTrader) OpenShort(symbol string, quantity float64, leverage int) (map[string]any, error) {
	logger.Infof("[Bybit] ===== OpenShort called: symbol=%s, qty=%.6f, leverage=%d =====", symbol, quantity, leverage)

	// 先撤销此 symbol 的所有挂单（清理旧订单）
	if err := t.CancelAllOrders(symbol); err != nil {
		logger.Infof("⚠️ [Bybit] Failed to cancel old pending orders: %v", err)
	}
	// 同时撤销条件单（止损/止盈）—— Bybit 单独维护它们
	if err := t.CancelStopOrders(symbol); err != nil {
		logger.Infof("⚠️ [Bybit] Failed to cancel old stop orders: %v", err)
	}

	// 先设置杠杆
	if err := t.SetLeverage(symbol, leverage); err != nil {
		logger.Infof("⚠️ [Bybit] Failed to set leverage: %v", err)
	}

	// 使用 FormatQuantity 格式化数量
	qtyStr, _ := t.FormatQuantity(symbol, quantity)

	params := map[string]any{
		"category":    "linear",
		"symbol":      symbol,
		"side":        "Sell",
		"orderType":   "Market",
		"qty":         qtyStr,
		"positionIdx": 0, // 单向持仓模式
	}

	logger.Infof("[Bybit] OpenShort placing order: %+v", params)

	result, err := t.client.NewUtaBybitServiceWithParams(params).PlaceOrder(context.Background())
	if err != nil {
		return nil, fmt.Errorf("Bybit open short failed: %w", err)
	}

	// 清除缓存
	t.clearCache()

	return t.parseOpenOrderResult(result, qtyStr)
}

// CloseLong 平多仓
func (t *BybitTrader) CloseLong(symbol string, quantity float64) (map[string]any, error) {
	// 如果 quantity = 0，获取当前仓位数量
	if quantity == 0 {
		positions, err := t.GetPositions()
		if err != nil {
			return nil, err
		}
		for _, pos := range positions {
			side, _ := pos["side"].(string)
			if pos["symbol"] == symbol && strings.ToLower(side) == "long" {
				quantity = pos["positionAmt"].(float64)
				break
			}
		}
	}

	if quantity <= 0 {
		return nil, fmt.Errorf("no long position to close")
	}

	// 使用 FormatQuantity 格式化数量
	qtyStr, _ := t.FormatQuantity(symbol, quantity)

	params := map[string]any{
		"category":    "linear",
		"symbol":      symbol,
		"side":        "Sell", // 用 Sell 平多
		"orderType":   "Market",
		"qty":         qtyStr,
		"positionIdx": 0,
		"reduceOnly":  true,
	}

	result, err := t.client.NewUtaBybitServiceWithParams(params).PlaceOrder(context.Background())
	if err != nil {
		return nil, fmt.Errorf("Bybit close long failed: %w", err)
	}

	// 清除缓存
	t.clearCache()

	return t.parseOrderResult(result)
}

// CloseShort 平空仓
func (t *BybitTrader) CloseShort(symbol string, quantity float64) (map[string]any, error) {
	// 如果 quantity = 0，获取当前仓位数量
	if quantity == 0 {
		positions, err := t.GetPositions()
		if err != nil {
			return nil, err
		}
		for _, pos := range positions {
			side, _ := pos["side"].(string)
			if pos["symbol"] == symbol && strings.ToLower(side) == "short" {
				quantity = -pos["positionAmt"].(float64) // 空头仓位为负数
				break
			}
		}
	}

	if quantity <= 0 {
		return nil, fmt.Errorf("no short position to close")
	}

	// 使用 FormatQuantity 格式化数量
	qtyStr, _ := t.FormatQuantity(symbol, quantity)

	params := map[string]any{
		"category":    "linear",
		"symbol":      symbol,
		"side":        "Buy", // 用 Buy 平空
		"orderType":   "Market",
		"qty":         qtyStr,
		"positionIdx": 0,
		"reduceOnly":  true,
	}

	result, err := t.client.NewUtaBybitServiceWithParams(params).PlaceOrder(context.Background())
	if err != nil {
		return nil, fmt.Errorf("Bybit close short failed: %w", err)
	}

	// 清除缓存
	t.clearCache()

	return t.parseOrderResult(result)
}

// SetLeverage 设置杠杆
func (t *BybitTrader) SetLeverage(symbol string, leverage int) error {
	params := map[string]any{
		"category":     "linear",
		"symbol":       symbol,
		"buyLeverage":  fmt.Sprintf("%d", leverage),
		"sellLeverage": fmt.Sprintf("%d", leverage),
	}

	result, err := t.client.NewUtaBybitServiceWithParams(params).SetPositionLeverage(context.Background())
	if err != nil {
		// 如果杠杆已是目标值，Bybit 会返回错误，忽略这种情况
		if strings.Contains(err.Error(), "leverage not modified") {
			return nil
		}
		return fmt.Errorf("failed to set leverage: %w", err)
	}

	if result.RetCode != 0 && result.RetCode != 110043 { // 110043 = 杠杆未修改
		return fmt.Errorf("failed to set leverage: %s", result.RetMsg)
	}

	return nil
}

// SetMarginMode 设置仓位保证金模式
func (t *BybitTrader) SetMarginMode(symbol string, isCrossMargin bool) error {
	tradeMode := 1 // 逐仓保证金
	if isCrossMargin {
		tradeMode = 0 // 全仓保证金
	}

	params := map[string]any{
		"category":  "linear",
		"symbol":    symbol,
		"tradeMode": tradeMode,
	}

	result, err := t.client.NewUtaBybitServiceWithParams(params).SwitchPositionMargin(context.Background())
	if err != nil {
		if strings.Contains(err.Error(), "Cross/isolated margin mode is not modified") {
			return nil
		}
		return fmt.Errorf("failed to set margin mode: %w", err)
	}

	if result.RetCode != 0 && result.RetCode != 110026 { // 已处于目标模式
		return fmt.Errorf("failed to set margin mode: %s", result.RetMsg)
	}

	return nil
}

// GetMarketPrice 获取市场价格
func (t *BybitTrader) GetMarketPrice(symbol string) (float64, error) {
	params := map[string]any{
		"category": "linear",
		"symbol":   symbol,
	}

	result, err := t.client.NewUtaBybitServiceWithParams(params).GetMarketTickers(context.Background())
	if err != nil {
		return 0, fmt.Errorf("failed to get market price: %w", err)
	}

	if result.RetCode != 0 {
		return 0, fmt.Errorf("API error: %s", result.RetMsg)
	}

	resultData, ok := result.Result.(map[string]any)
	if !ok {
		return 0, fmt.Errorf("return format error")
	}

	list, _ := resultData["list"].([]any)

	if len(list) == 0 {
		return 0, fmt.Errorf("price data not found for %s", symbol)
	}

	ticker, _ := list[0].(map[string]any)
	lastPriceStr, _ := ticker["lastPrice"].(string)
	lastPrice, err := strconv.ParseFloat(lastPriceStr, 64)
	if err != nil {
		return 0, fmt.Errorf("failed to parse price: %w", err)
	}

	return lastPrice, nil
}

// SetStopLoss 设置止损单
func (t *BybitTrader) SetStopLoss(symbol string, positionSide string, quantity, stopPrice float64) error {
	side := "Sell" // LONG 止损使用 Sell
	if positionSide == "SHORT" {
		side = "Buy" // SHORT 止损使用 Buy
	}

	// 获取当前价格以确定 triggerDirection
	currentPrice, err := t.GetMarketPrice(symbol)
	if err != nil {
		return err
	}

	triggerDirection := 2 // 价格下跌触发（默认多头止损）
	if stopPrice > currentPrice {
		triggerDirection = 1 // 价格上涨触发（空头止损）
	}

	// 使用 FormatQuantity 格式化数量
	qtyStr, _ := t.FormatQuantity(symbol, quantity)

	params := map[string]any{
		"category":         "linear",
		"symbol":           symbol,
		"side":             side,
		"orderType":        "Market",
		"qty":              qtyStr,
		"triggerPrice":     fmt.Sprintf("%v", stopPrice),
		"triggerDirection": triggerDirection,
		"triggerBy":        "LastPrice",
		"reduceOnly":       true,
	}

	result, err := t.client.NewUtaBybitServiceWithParams(params).PlaceOrder(context.Background())
	if err != nil {
		return fmt.Errorf("failed to set stop loss: %w", err)
	}

	if result.RetCode != 0 {
		return fmt.Errorf("failed to set stop loss: %s", result.RetMsg)
	}

	logger.Infof("  ✓ [Bybit] Stop loss order set: %s @ %.2f", symbol, stopPrice)
	return nil
}

// SetTakeProfit 设置止盈单
func (t *BybitTrader) SetTakeProfit(symbol string, positionSide string, quantity, takeProfitPrice float64) error {
	side := "Sell" // LONG 止盈使用 Sell
	if positionSide == "SHORT" {
		side = "Buy" // SHORT 止盈使用 Buy
	}

	// 获取当前价格以确定 triggerDirection
	currentPrice, err := t.GetMarketPrice(symbol)
	if err != nil {
		return err
	}

	triggerDirection := 1 // 价格上涨触发（默认多头止盈）
	if takeProfitPrice < currentPrice {
		triggerDirection = 2 // 价格下跌触发（空头止盈）
	}

	// 使用 FormatQuantity 格式化数量
	qtyStr, _ := t.FormatQuantity(symbol, quantity)

	params := map[string]any{
		"category":         "linear",
		"symbol":           symbol,
		"side":             side,
		"orderType":        "Market",
		"qty":              qtyStr,
		"triggerPrice":     fmt.Sprintf("%v", takeProfitPrice),
		"triggerDirection": triggerDirection,
		"triggerBy":        "LastPrice",
		"reduceOnly":       true,
	}

	result, err := t.client.NewUtaBybitServiceWithParams(params).PlaceOrder(context.Background())
	if err != nil {
		return fmt.Errorf("failed to set take profit: %w", err)
	}

	if result.RetCode != 0 {
		return fmt.Errorf("failed to set take profit: %s", result.RetMsg)
	}

	logger.Infof("  ✓ [Bybit] Take profit order set: %s @ %.2f", symbol, takeProfitPrice)
	return nil
}

// CancelStopLossOrders 撤销止损单
func (t *BybitTrader) CancelStopLossOrders(symbol string) error {
	return t.cancelConditionalOrders(symbol, "StopLoss")
}

// CancelTakeProfitOrders 撤销止盈单
func (t *BybitTrader) CancelTakeProfitOrders(symbol string) error {
	return t.cancelConditionalOrders(symbol, "TakeProfit")
}

// CancelAllOrders 撤销全部挂单
func (t *BybitTrader) CancelAllOrders(symbol string) error {
	params := map[string]any{
		"category": "linear",
		"symbol":   symbol,
	}

	_, err := t.client.NewUtaBybitServiceWithParams(params).CancelAllOrders(context.Background())
	if err != nil {
		return fmt.Errorf("failed to cancel all orders: %w", err)
	}

	return nil
}

// CancelStopOrders 撤销所有止损和止盈订单
func (t *BybitTrader) CancelStopOrders(symbol string) error {
	if err := t.CancelStopLossOrders(symbol); err != nil {
		logger.Infof("⚠️ [Bybit] Failed to cancel stop loss orders: %v", err)
	}
	if err := t.CancelTakeProfitOrders(symbol); err != nil {
		logger.Infof("⚠️ [Bybit] Failed to cancel take profit orders: %v", err)
	}
	return nil
}

func (t *BybitTrader) cancelConditionalOrders(symbol string, orderType string) error {
	// 先获取所有条件单
	params := map[string]any{
		"category":    "linear",
		"symbol":      symbol,
		"orderFilter": "StopOrder", // 条件单
	}

	result, err := t.client.NewUtaBybitServiceWithParams(params).GetOpenOrders(context.Background())
	if err != nil {
		return fmt.Errorf("failed to get conditional orders: %w", err)
	}

	if result.RetCode != 0 {
		return nil // 无订单
	}

	resultData, ok := result.Result.(map[string]any)
	if !ok {
		return nil
	}

	list, _ := resultData["list"].([]any)

	// 撤销匹配的订单
	for _, item := range list {
		order, ok := item.(map[string]any)
		if !ok {
			continue
		}

		orderId, _ := order["orderId"].(string)
		stopOrderType, _ := order["stopOrderType"].(string)

		// 按类型筛选
		shouldCancel := false
		if orderType == "StopLoss" && (stopOrderType == "StopLoss" || stopOrderType == "Stop") {
			shouldCancel = true
		}
		if orderType == "TakeProfit" && (stopOrderType == "TakeProfit" || stopOrderType == "PartialTakeProfit") {
			shouldCancel = true
		}

		if shouldCancel && orderId != "" {
			cancelParams := map[string]any{
				"category": "linear",
				"symbol":   symbol,
				"orderId":  orderId,
			}
			t.client.NewUtaBybitServiceWithParams(cancelParams).CancelOrder(context.Background())
		}
	}

	return nil
}

// GetOrderStatus 获取订单状态
func (t *BybitTrader) GetOrderStatus(symbol string, orderID string) (map[string]any, error) {
	params := map[string]any{
		"category": "linear",
		"symbol":   symbol,
		"orderId":  orderID,
	}

	result, err := t.client.NewUtaBybitServiceWithParams(params).GetOrderHistory(context.Background())
	if err != nil {
		return nil, fmt.Errorf("failed to get order status: %w", err)
	}

	if result.RetCode != 0 {
		return nil, fmt.Errorf("API error: %s", result.RetMsg)
	}

	resultData, ok := result.Result.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("return format error")
	}

	list, _ := resultData["list"].([]any)
	if len(list) == 0 {
		return nil, fmt.Errorf("order %s not found", orderID)
	}

	order, _ := list[0].(map[string]any)

	// 解析订单数据
	status, _ := order["orderStatus"].(string)
	avgPriceStr, _ := order["avgPrice"].(string)
	cumExecQtyStr, _ := order["cumExecQty"].(string)
	cumExecFeeStr, _ := order["cumExecFee"].(string)

	avgPrice, _ := strconv.ParseFloat(avgPriceStr, 64)
	executedQty, _ := strconv.ParseFloat(cumExecQtyStr, 64)
	commission, _ := strconv.ParseFloat(cumExecFeeStr, 64)

	// 将状态转换为统一格式
	unifiedStatus := status
	switch status {
	case "Filled":
		unifiedStatus = "FILLED"
	case "New", "Created":
		unifiedStatus = "NEW"
	case "Cancelled", "Rejected":
		unifiedStatus = "CANCELED"
	case "PartiallyFilled":
		unifiedStatus = "PARTIALLY_FILLED"
	}

	return map[string]any{
		"orderId":     orderID,
		"status":      unifiedStatus,
		"avgPrice":    avgPrice,
		"executedQty": executedQty,
		"commission":  commission,
	}, nil
}

// GetOpenOrders 获取指定交易对象的全部挂单
func (t *BybitTrader) GetOpenOrders(symbol string) ([]types.OpenOrder, error) {
	var result []types.OpenOrder

	// 获取条件单（止损、止盈）
	params := map[string]any{
		"category":    "linear",
		"symbol":      symbol,
		"orderFilter": "StopOrder",
	}

	resp, err := t.client.NewUtaBybitServiceWithParams(params).GetOpenOrders(context.Background())
	if err != nil {
		return nil, fmt.Errorf("failed to get open orders: %w", err)
	}

	if resp.RetCode == 0 {
		resultData, ok := resp.Result.(map[string]any)
		if ok {
			list, _ := resultData["list"].([]any)
			for _, item := range list {
				order, ok := item.(map[string]any)
				if !ok {
					continue
				}

				orderId, _ := order["orderId"].(string)
				sym, _ := order["symbol"].(string)
				side, _ := order["side"].(string)
				orderType, _ := order["orderType"].(string)
				stopOrderType, _ := order["stopOrderType"].(string)
				triggerPrice, _ := order["triggerPrice"].(string)
				qty, _ := order["qty"].(string)

				price, _ := strconv.ParseFloat(triggerPrice, 64)
				quantity, _ := strconv.ParseFloat(qty, 64)

				// 根据 stopOrderType 确定类型
				displayType := orderType
				if stopOrderType != "" {
					displayType = stopOrderType
				}

				result = append(result, types.OpenOrder{
					OrderID:      orderId,
					Symbol:       sym,
					Side:         side,
					PositionSide: "", // Bybit UTA 不使用 positionSide
					Type:         displayType,
					Price:        0,
					StopPrice:    price,
					Quantity:     quantity,
					Status:       "NEW",
				})
			}
		}
	}

	return result, nil
}

// PlaceLimitOrder 为网格交易提交限价单
// 实现 GridTrader 接口
func (t *BybitTrader) PlaceLimitOrder(req *types.LimitOrderRequest) (*types.LimitOrderResult, error) {
	// 格式化数量
	qtyStr, err := t.FormatQuantity(req.Symbol, req.Quantity)
	if err != nil {
		return nil, fmt.Errorf("failed to format quantity: %w", err)
	}

	// 格式化价格
	priceStr := fmt.Sprintf("%.8f", req.Price)

	// 如果指定了杠杆则进行设置
	if req.Leverage > 0 {
		if err := t.SetLeverage(req.Symbol, req.Leverage); err != nil {
			logger.Warnf("[Bybit] Failed to set leverage: %v", err)
		}
	}

	// 判断方向
	side := "Buy"
	if req.Side == "SELL" {
		side = "Sell"
	}

	params := map[string]any{
		"category":    "linear",
		"symbol":      req.Symbol,
		"side":        side,
		"orderType":   "Limit",
		"qty":         qtyStr,
		"price":       priceStr,
		"timeInForce": "GTC", // 撤销前有效（Good Till Cancel）
		"positionIdx": 0,     // 单向持仓模式
	}

	// 如果指定了只减仓则添加对应标记
	if req.ReduceOnly {
		params["reduceOnly"] = true
	}

	logger.Infof("[Bybit] PlaceLimitOrder: %s %s @ %s, qty=%s", req.Symbol, side, priceStr, qtyStr)

	result, err := t.client.NewUtaBybitServiceWithParams(params).PlaceOrder(context.Background())
	if err != nil {
		return nil, fmt.Errorf("failed to place limit order: %w", err)
	}

	// 解析结果
	orderID := ""
	if result.RetCode == 0 {
		if resultData, ok := result.Result.(map[string]any); ok {
			if id, ok := resultData["orderId"].(string); ok {
				orderID = id
			}
		}
	} else {
		return nil, fmt.Errorf("Bybit order failed: %s", result.RetMsg)
	}

	logger.Infof("✓ [Bybit] Limit order placed: %s %s @ %s, qty=%s, orderID=%s",
		req.Symbol, side, priceStr, qtyStr, orderID)

	return &types.LimitOrderResult{
		OrderID:      orderID,
		ClientID:     req.ClientID,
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
func (t *BybitTrader) CancelOrder(symbol, orderID string) error {
	params := map[string]any{
		"category": "linear",
		"symbol":   symbol,
		"orderId":  orderID,
	}

	result, err := t.client.NewUtaBybitServiceWithParams(params).CancelOrder(context.Background())
	if err != nil {
		return fmt.Errorf("failed to cancel order: %w", err)
	}

	if result.RetCode != 0 {
		return fmt.Errorf("Bybit cancel order failed: %s", result.RetMsg)
	}

	logger.Infof("✓ [Bybit] Order cancelled: %s %s", symbol, orderID)
	return nil
}

// GetOrderBook 获取指定交易对象的订单簿
// 实现 GridTrader 接口
func (t *BybitTrader) GetOrderBook(symbol string, depth int) (bids, asks [][]float64, err error) {
	if depth <= 0 {
		depth = 25
	}

	// 由于 SDK 不暴露 GetOrderbook，直接使用 HTTP 请求
	url := fmt.Sprintf("https://api.bybit.com/v5/market/orderbook?category=linear&symbol=%s&limit=%d", symbol, depth)
	resp, err := http.Get(url)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get order book: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(body))
	}

	var result struct {
		RetCode int    `json:"retCode"`
		RetMsg  string `json:"retMsg"`
		Result  struct {
			S string     `json:"s"` // symbol
			B [][]string `json:"b"` // 买盘：[[price, size], ...]
			A [][]string `json:"a"` // 卖盘：[[price, size], ...]
		} `json:"result"`
	}

	if err := json.Unmarshal(body, &result); err != nil {
		return nil, nil, fmt.Errorf("failed to parse order book: %w", err)
	}

	if result.RetCode != 0 {
		return nil, nil, fmt.Errorf("Bybit get orderbook failed: %s", result.RetMsg)
	}

	// 解析买盘
	for _, b := range result.Result.B {
		if len(b) >= 2 {
			price, _ := strconv.ParseFloat(b[0], 64)
			qty, _ := strconv.ParseFloat(b[1], 64)
			bids = append(bids, []float64{price, qty})
		}
	}

	// 解析卖盘
	for _, a := range result.Result.A {
		if len(a) >= 2 {
			price, _ := strconv.ParseFloat(a[0], 64)
			qty, _ := strconv.ParseFloat(a[1], 64)
			asks = append(asks, []float64{price, qty})
		}
	}

	return bids, asks, nil
}
