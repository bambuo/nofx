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

// SetStopLoss Set stop-loss order (implements Trader interface)
// IMPORTANT: Uses StopLossOrder type (type=2) with TriggerPrice, NOT regular limit order
func (t *LighterTraderV2) SetStopLoss(symbol string, positionSide string, quantity, stopPrice float64) error {
	if t.txClient == nil {
		return fmt.Errorf("TxClient not initialized")
	}

	logger.Infof("🛑 LIGHTER Setting stop-loss: %s %s qty=%.4f, trigger=%.2f", symbol, positionSide, quantity, stopPrice)

	// Determine order direction (long position uses sell order, short position uses buy order)
	isAsk := (positionSide == "LONG" || positionSide == "long")

	// Create stop-loss order with TriggerPrice (type=2: StopLossOrder)
	_, err := t.CreateStopOrder(symbol, isAsk, quantity, stopPrice, "stop_loss")
	if err != nil {
		return fmt.Errorf("failed to set stop-loss: %w", err)
	}

	logger.Infof("✓ LIGHTER stop-loss set: trigger=%.2f", stopPrice)
	return nil
}

// SetTakeProfit Set take-profit order (implements Trader interface)
// IMPORTANT: Uses TakeProfitOrder type (type=4) with TriggerPrice, NOT regular limit order
func (t *LighterTraderV2) SetTakeProfit(symbol string, positionSide string, quantity, takeProfitPrice float64) error {
	if t.txClient == nil {
		return fmt.Errorf("TxClient not initialized")
	}

	logger.Infof("🎯 LIGHTER Setting take-profit: %s %s qty=%.4f, trigger=%.2f", symbol, positionSide, quantity, takeProfitPrice)

	// Determine order direction (long position uses sell order, short position uses buy order)
	isAsk := (positionSide == "LONG" || positionSide == "long")

	// Create take-profit order with TriggerPrice (type=4: TakeProfitOrder)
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

// GetOrderStatus Get order status (implements Trader interface)
func (t *LighterTraderV2) GetOrderStatus(symbol string, orderID string) (map[string]any, error) {
	// LIGHTER market orders are usually filled immediately
	// Try to query order status
	if err := t.ensureAuthToken(); err != nil {
		return nil, fmt.Errorf("invalid auth token: %w", err)
	}

	// URL encode auth token (contains colons that need encoding)
	// Authentication: Use "auth" query parameter (not Authorization header)
	encodedAuth := url.QueryEscape(t.authToken)

	// Build request URL with auth query parameter
	endpoint := fmt.Sprintf("%s/api/v1/order/%s?auth=%s", t.baseURL, orderID, encodedAuth)

	req, err := http.NewRequest("GET", endpoint, nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := t.client.Do(req)
	if err != nil {
		// Correct approach: return error on query failure, do not assume order is filled
		return nil, fmt.Errorf("failed to query order status: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}

	// Check HTTP status code
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("API returned status %d: %s", resp.StatusCode, string(body))
	}

	var order OrderResponse
	if err := json.Unmarshal(body, &order); err != nil {
		return nil, fmt.Errorf("failed to parse order response: %w, body: %s", err, string(body))
	}

	// Convert status to unified format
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

// Accept the exchange's hyphenated types and the older underscore aliases.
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

// CancelOrder Cancel a single order
// orderID can be either a numeric order_index or a tx_hash string
func (t *LighterTraderV2) CancelOrder(symbol, orderID string) error {
	if t.txClient == nil {
		return fmt.Errorf("TxClient not initialized")
	}

	// Get market index
	marketIndexU16, err := t.getMarketIndex(symbol)
	if err != nil {
		return fmt.Errorf("failed to get market index: %w", err)
	}
	marketIndex := int64(marketIndexU16)

	// Try to parse orderID as numeric order_index first
	orderIndex, err := strconv.ParseInt(orderID, 10, 64)
	if err != nil {
		// orderID is a tx_hash, need to query order to get numeric order_index
		logger.Debugf("📋 LIGHTER CancelOrder: orderID is tx_hash, querying order...")
		orderIndex, err = t.getOrderIndexByTxHash(symbol, orderID)
		if err != nil {
			return fmt.Errorf("failed to get order index from tx_hash: %w", err)
		}
	}

	// Build cancel order request
	txReq := &types.CancelOrderTxReq{
		MarketIndex: marketIndex,
		Index:       orderIndex,
	}

	// Sign transaction using SDK
	// Must provide FromAccountIndex and ApiKeyIndex for nonce auto-fetch to work
	nonce := int64(-1) // -1 means auto-fetch
	apiKeyIdx := t.apiKeyIndex
	tx, err := t.txClient.GetCancelOrderTransaction(txReq, &types.TransactOpts{
		FromAccountIndex: &t.accountIndex,
		ApiKeyIndex:      &apiKeyIdx,
		Nonce:            &nonce,
	})
	if err != nil {
		return fmt.Errorf("failed to sign cancel order: %w", err)
	}

	// Get tx_info from SDK (consistent with CreateOrder and other transactions)
	txInfo, err := tx.GetTxInfo()
	if err != nil {
		return fmt.Errorf("failed to get tx info: %w", err)
	}

	// Submit cancel order to LIGHTER API using unified submitOrder function
	_, err = t.submitOrder(int(tx.GetTxType()), txInfo)
	if err != nil {
		return fmt.Errorf("failed to submit cancel order: %w", err)
	}

	logger.Infof("✓ LIGHTER order canceled - ID: %s", orderID)
	return nil
}

// getOrderIndexByTxHash finds the numeric order_index by searching active orders for the tx_hash
func (t *LighterTraderV2) getOrderIndexByTxHash(symbol, txHash string) (int64, error) {
	// Get all active orders for this symbol
	orders, err := t.GetActiveOrders(symbol)
	if err != nil {
		return 0, fmt.Errorf("failed to get active orders: %w", err)
	}

	// Search for the order with matching tx_hash (order_id)
	for _, order := range orders {
		if order.OrderID == txHash {
			logger.Debugf("📋 LIGHTER Found order_index %d for tx_hash %s", order.OrderIndex, txHash)
			return order.OrderIndex, nil
		}
	}

	return 0, fmt.Errorf("order not found with tx_hash: %s (may already be filled or cancelled)", txHash)
}
