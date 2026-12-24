package lighter

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"nofx/logger"
	"strconv"
	"strings"

	"github.com/elliottech/lighter-go/types"
)

// SetStopLoss 设置止损单（实现 Trader 接口）
// 重要：使用带 TriggerPrice 的 StopLossOrder 类型（type=2），而非普通限价单
func (t *LighterTraderV2) SetStopLoss(symbol string, positionSide string, quantity, stopPrice float64) error {
	if t.txClient == nil {
		return fmt.Errorf("TxClient not initialized")
	}

	logger.Infof("🛑 LIGHTER Setting stop-loss: %s %s qty=%.4f, trigger=%.2f", symbol, positionSide, quantity, stopPrice)

	// 确定订单方向（多头仓位用卖单，空头仓位用买单）
	isAsk := (positionSide == "LONG" || positionSide == "long")

	// 创建带 TriggerPrice 的止损单（type=2：StopLossOrder）
	_, err := t.CreateStopOrder(symbol, isAsk, quantity, stopPrice, "stop_loss")
	if err != nil {
		return fmt.Errorf("failed to set stop-loss: %w", err)
	}

	logger.Infof("✓ LIGHTER stop-loss set: trigger=%.2f", stopPrice)
	return nil
}

// SetTakeProfit 设置止盈单（实现 Trader 接口）
// 重要：使用带 TriggerPrice 的 TakeProfitOrder 类型（type=4），而非普通限价单
func (t *LighterTraderV2) SetTakeProfit(symbol string, positionSide string, quantity, takeProfitPrice float64) error {
	if t.txClient == nil {
		return fmt.Errorf("TxClient not initialized")
	}

	logger.Infof("🎯 LIGHTER Setting take-profit: %s %s qty=%.4f, trigger=%.2f", symbol, positionSide, quantity, takeProfitPrice)

	// 确定订单方向（多头仓位用卖单，空头仓位用买单）
	isAsk := (positionSide == "LONG" || positionSide == "long")

	// 创建带 TriggerPrice 的止盈单（type=4：TakeProfitOrder）
	_, err := t.CreateStopOrder(symbol, isAsk, quantity, takeProfitPrice, "take_profit")
	if err != nil {
		return fmt.Errorf("failed to set take-profit: %w", err)
	}

	logger.Infof("✓ LIGHTER take-profit set: trigger=%.2f", takeProfitPrice)
	return nil
}

func (t *LighterTraderV2) CancelAllOrders(symbol string) error {
	return t.cancelMatching(symbol, func(OrderResponse) bool { return true })
}

// GetOrderStatus 获取订单状态（实现 Trader 接口）
func (t *LighterTraderV2) GetOrderStatus(symbol string, orderID string) (map[string]any, error) {
	// LIGHTER 市价单通常立即成交
	// 尝试查询订单状态
	if err := t.ensureAuthToken(); err != nil {
		return nil, fmt.Errorf("invalid auth token: %w", err)
	}

	// 对 auth token 进行 URL 编码（其中冒号需要编码）
	// 认证：使用 "auth" 查询参数（而非 Authorization 请求头）
	encodedAuth := url.QueryEscape(t.authToken)

	// 构建带 auth 查询参数的请求 URL
	endpoint := fmt.Sprintf("%s/api/v1/order/%s?auth=%s", t.baseURL, orderID, encodedAuth)

	req, err := http.NewRequest("GET", endpoint, nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := t.client.Do(req)
	if err != nil {
		// 正确做法：查询失败时返回错误，不要假定订单已成交
		return nil, fmt.Errorf("failed to query order status: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}

	// 检查 HTTP 状态码
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("API returned status %d: %s", resp.StatusCode, string(body))
	}

	var order OrderResponse
	if err := json.Unmarshal(body, &order); err != nil {
		return nil, fmt.Errorf("failed to parse order response: %w, body: %s", err, string(body))
	}

	// 将状态转换为统一格式
	unifiedStatus := order.Status
	switch order.Status {
	case "filled":
		unifiedStatus = "FILLED"
	case "open":
		unifiedStatus = "NEW"
	case "cancelled":
		unifiedStatus = "CANCELED"
	}

	return map[string]any{
		"orderId":     order.OrderID,
		"status":      unifiedStatus,
		"avgPrice":    order.Price,
		"executedQty": order.FilledBaseAmount,
		"commission":  0.0,
	}, nil
}

// 接受交易所的连字符类型和较旧的以下划线别名。
func protectiveType(kind string) string {
	switch strings.ReplaceAll(strings.ToLower(kind), "_", "-") {
	case "stop", "stop-loss", "stop-loss-limit":
		return "stop_loss"
	case "take-profit", "take-profit-limit":
		return "take_profit"
	}
	return ""
}

func (t *LighterTraderV2) CancelStopLossOrders(symbol string) error {
	return t.cancelMatching(symbol, func(o OrderResponse) bool { return protectiveType(o.Type) == "stop_loss" })
}

func (t *LighterTraderV2) CancelTakeProfitOrders(symbol string) error {
	return t.cancelMatching(symbol, func(o OrderResponse) bool { return protectiveType(o.Type) == "take_profit" })
}

func (t *LighterTraderV2) CancelStopOrders(symbol string) error {
	return t.cancelMatching(symbol, func(o OrderResponse) bool { return protectiveType(o.Type) != "" })
}

func (t *LighterTraderV2) cancelMatching(symbol string, match func(OrderResponse) bool) error {
	if t.txClient == nil {
		return fmt.Errorf("TxClient not initialized")
	}
	orders, err := t.GetActiveOrders(symbol)
	if err != nil {
		return fmt.Errorf("get active orders: %w", err)
	}
	var failures []error
	for _, order := range orders {
		if !match(order) {
			continue
		}
		if order.OrderIndex <= 0 {
			failures = append(failures, fmt.Errorf("order %q missing valid order_index", order.OrderID))
			continue
		}
		id := strconv.FormatInt(order.OrderIndex, 10)
		if err := t.CancelOrder(symbol, id); err != nil {
			failures = append(failures, fmt.Errorf("cancel order %s: %w", id, err))
		}
	}
	return errors.Join(failures...)
}

func (t *LighterTraderV2) GetActiveOrders(symbol string) ([]OrderResponse, error) {
	market, err := t.getMarketInfo(symbol)
	if err != nil {
		return nil, err
	}
	orders, err := t.queryOrders("accountActiveOrders", url.Values{"market_id": {strconv.Itoa(int(market.MarketID))}})
	if err != nil {
		return nil, err
	}
	for _, o := range orders {
		if o.MarketIndex != int(market.MarketID) {
			return nil, fmt.Errorf("unexpected market %d for %s", o.MarketIndex, symbol)
		}
	}
	return orders, nil
}

func (t *LighterTraderV2) queryOrders(endpoint string, params url.Values) ([]OrderResponse, error) {
	if err := t.ensureAuthToken(); err != nil {
		return nil, err
	}
	params.Set("account_index", strconv.FormatInt(t.accountIndex, 10))
	req, err := http.NewRequest(http.MethodGet, t.baseURL+"/api/v1/"+endpoint+"?"+params.Encode(), nil)
	if err != nil {
		return nil, err
	}
	t.accountMutex.RLock()
	req.Header.Set("Authorization", t.authToken)
	t.accountMutex.RUnlock()
	resp, err := t.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s HTTP %d", endpoint, resp.StatusCode)
	}
	var result struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Orders  []OrderResponse `json:"orders"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, err
	}
	if result.Code != 200 {
		return nil, fmt.Errorf("%s (code %d): %s", endpoint, result.Code, result.Message)
	}
	if result.Orders == nil {
		return nil, fmt.Errorf("%s missing orders", endpoint)
	}
	for _, o := range result.Orders {
		if o.OwnerAccountIndex != 0 && o.OwnerAccountIndex != t.accountIndex {
			return nil, fmt.Errorf("%s returned another account", endpoint)
		}
	}
	return result.Orders, nil
}

// CancelOrder 撤销单个订单
// orderID 可以是数字 order_index 或 tx_hash 字符串
func (t *LighterTraderV2) CancelOrder(symbol, orderID string) error {
	if t.txClient == nil {
		return fmt.Errorf("TxClient not initialized")
	}

	// 获取市场索引
	marketIndexU16, err := t.getMarketIndex(symbol)
	if err != nil {
		return fmt.Errorf("failed to get market index: %w", err)
	}
	marketIndex := int64(marketIndexU16)

	// 先尝试将 orderID 解析为数字 order_index
	orderIndex, err := strconv.ParseInt(orderID, 10, 64)
	if err != nil {
		// orderID 是 tx_hash，需要查询订单以获得数字 order_index
		logger.Debugf("📋 LIGHTER CancelOrder: orderID is tx_hash, querying order...")
		orderIndex, err = t.getOrderIndexByTxHash(symbol, orderID)
		if err != nil {
			return fmt.Errorf("failed to get order index from tx_hash: %w", err)
		}
	}

	// 构建撤单请求
	txReq := &types.CancelOrderTxReq{
		MarketIndex: marketIndex,
		Index:       orderIndex,
	}

	// 使用 SDK 签名交易
	// 必须提供 FromAccountIndex 和 ApiKeyIndex，nonce 自动获取才能工作
	nonce := int64(-1) // -1 表示自动获取
	apiKeyIdx := t.apiKeyIndex
	tx, err := t.txClient.GetCancelOrderTransaction(txReq, &types.TransactOpts{
		FromAccountIndex: &t.accountIndex,
		ApiKeyIndex:      &apiKeyIdx,
		Nonce:            &nonce,
	})
	if err != nil {
		return fmt.Errorf("failed to sign cancel order: %w", err)
	}

	// 从 SDK 获取 tx_info（与 CreateOrder 及其他交易一致）
	txInfo, err := tx.GetTxInfo()
	if err != nil {
		return fmt.Errorf("failed to get tx info: %w", err)
	}

	// 使用统一 submitOrder 函数向 LIGHTER API 提交撤单
	_, err = t.submitOrder(int(tx.GetTxType()), txInfo)
	if err != nil {
		return fmt.Errorf("failed to submit cancel order: %w", err)
	}

	logger.Infof("✓ LIGHTER order canceled - ID: %s", orderID)
	return nil
}

// getOrderIndexByTxHash 在活跃订单中搜索 tx_hash 以找到数字 order_index
func (t *LighterTraderV2) getOrderIndexByTxHash(symbol, txHash string) (int64, error) {
	// 获取此 symbol 的所有活跃订单
	orders, err := t.GetActiveOrders(symbol)
	if err != nil {
		return 0, fmt.Errorf("failed to get active orders: %w", err)
	}

	// 搜索 tx_hash（order_id）匹配的订单
	for _, order := range orders {
		if order.OrderID == txHash {
			logger.Debugf("📋 LIGHTER Found order_index %d for tx_hash %s", order.OrderIndex, txHash)
			return order.OrderIndex, nil
		}
	}

	return 0, fmt.Errorf("order not found with tx_hash: %s (may already be filled or cancelled)", txHash)
}
