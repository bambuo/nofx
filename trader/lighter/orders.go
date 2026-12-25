package lighter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"nofx/logger"
	"strconv"
	"strings"
	"time"

	tradingdomain "nofx/domain/trading"

	"github.com/elliottech/lighter-go/types"
	"github.com/shopspring/decimal"
)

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

// Order 查询订单状态。
func (t *LighterTraderV2) Order(ctx context.Context, instrument tradingdomain.InstrumentID, orderID string) (tradingdomain.OrderReport, error) {
	if err := t.ensureAuthToken(); err != nil {
		return tradingdomain.OrderReport{}, fmt.Errorf("invalid auth token: %w", err)
	}
	encodedAuth := url.QueryEscape(t.authToken)
	endpoint := fmt.Sprintf("%s/api/v1/order/%s?auth=%s", t.baseURL, orderID, encodedAuth)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return tradingdomain.OrderReport{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.client.Do(req)
	if err != nil {
		return tradingdomain.OrderReport{}, fmt.Errorf("failed to query order status: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return tradingdomain.OrderReport{}, fmt.Errorf("failed to read response body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return tradingdomain.OrderReport{}, fmt.Errorf("API returned status %d: %s", resp.StatusCode, string(body))
	}
	var order OrderResponse
	if err := json.Unmarshal(body, &order); err != nil {
		return tradingdomain.OrderReport{}, fmt.Errorf("failed to parse order response: %w, body: %s", err, string(body))
	}
	base := tradingdomain.OrderReport{
		VenueOrderID: orderID, Instrument: instrument, State: tradingdomain.OrderUnknown,
		Commission: tradingdomain.ZeroMoney("USDC"), ObservedAt: time.Now().UTC(),
	}
	report, err := lighterOrderResponseReport(order, base)
	if err != nil {
		return base, err
	}
	if order.OrderID != "" {
		report.VenueOrderID = order.OrderID
	}
	if strings.EqualFold(order.Type, "limit") {
		if raw, err := decimal.NewFromString(strings.TrimSpace(order.Price)); err == nil && raw.IsPositive() {
			report.LimitPrice, _ = tradingdomain.NewPrice(raw)
		}
	}
	return report, nil
}

func (t *LighterTraderV2) cancelMatchingContext(ctx context.Context, symbol string, match func(OrderResponse) bool) error {
	if t.txClient == nil {
		return fmt.Errorf("TxClient not initialized")
	}
	orders, err := t.getActiveOrdersContext(ctx, symbol)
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
		if err := t.cancelOrderContext(ctx, symbol, id); err != nil {
			failures = append(failures, fmt.Errorf("cancel order %s: %w", id, err))
		}
	}
	return errors.Join(failures...)
}

// CancelOrders 按作用域撤销订单。
func (t *LighterTraderV2) CancelOrders(ctx context.Context, request tradingdomain.CancelOrderRequest) error {
	symbol := request.Instrument.Symbol
	switch request.Scope {
	case tradingdomain.CancelSingle:
		return t.cancelOrderContext(ctx, symbol, request.OrderID)
	case tradingdomain.CancelStopLoss:
		return t.cancelMatchingContext(ctx, symbol, func(o OrderResponse) bool { return protectiveType(o.Type) == "stop_loss" })
	case tradingdomain.CancelTakeProfit:
		return t.cancelMatchingContext(ctx, symbol, func(o OrderResponse) bool { return protectiveType(o.Type) == "take_profit" })
	case tradingdomain.CancelAllProtection:
		return t.cancelMatchingContext(ctx, symbol, func(o OrderResponse) bool { return protectiveType(o.Type) != "" })
	case tradingdomain.CancelAll:
		return t.cancelMatchingContext(ctx, symbol, func(OrderResponse) bool { return true })
	default:
		return fmt.Errorf("invalid cancel scope %q", request.Scope)
	}
}

// OpenOrders 获取指定交易对象的全部挂单。
func (t *LighterTraderV2) OpenOrders(ctx context.Context, instrument tradingdomain.InstrumentID) ([]tradingdomain.RestingOrder, error) {
	activeOrders, err := t.getActiveOrdersContext(ctx, instrument.Symbol)
	if err != nil {
		return nil, fmt.Errorf("failed to get active orders: %w", err)
	}
	result := make([]tradingdomain.RestingOrder, 0, len(activeOrders))
	for _, order := range activeOrders {
		side := tradingdomain.OrderBuy
		if order.IsAsk {
			side = tradingdomain.OrderSell
		}
		orderType := tradingdomain.OrderTypeLimit
		switch {
		case strings.EqualFold(order.Type, "market"):
			orderType = tradingdomain.OrderTypeMarket
		case protectiveType(order.Type) == "stop_loss":
			orderType = tradingdomain.OrderTypeStopMarket
		case protectiveType(order.Type) == "take_profit":
			orderType = tradingdomain.OrderTypeTakeProfitMarket
		}
		positionSide := tradingdomain.PositionLong
		if order.ReduceOnly {
			if side == tradingdomain.OrderBuy {
				positionSide = tradingdomain.PositionShort
			}
		} else if side == tradingdomain.OrderSell {
			positionSide = tradingdomain.PositionShort
		}
		priceRaw, _ := decimal.NewFromString(strings.TrimSpace(order.Price))
		triggerRaw, _ := decimal.NewFromString(strings.TrimSpace(order.TriggerPrice))
		quantityRaw := strings.TrimSpace(order.RemainingBaseAmount)
		if quantityRaw == "" || quantityRaw == "0" {
			quantityRaw = order.InitialBaseAmount
		}
		quantityDec, _ := decimal.NewFromString(strings.TrimSpace(quantityRaw))
		price, _ := tradingdomain.NewPrice(priceRaw)
		trigger, _ := tradingdomain.NewPrice(triggerRaw)
		quantity, _ := tradingdomain.NewQuantity(quantityDec.Abs())
		orderID := order.OrderID
		if orderID == "" && order.OrderIndex > 0 {
			orderID = strconv.FormatInt(order.OrderIndex, 10)
		}
		result = append(result, tradingdomain.RestingOrder{
			OrderID: orderID, Instrument: instrument, Side: side, PositionSide: positionSide,
			Type: orderType, Price: price, TriggerPrice: trigger, Quantity: quantity, State: tradingdomain.OrderOpen,
		})
	}
	return result, nil
}

func (t *LighterTraderV2) GetActiveOrders(symbol string) ([]OrderResponse, error) {
	return t.getActiveOrdersContext(context.Background(), symbol)
}

func (t *LighterTraderV2) getActiveOrdersContext(ctx context.Context, symbol string) ([]OrderResponse, error) {
	market, err := t.getMarketInfo(symbol)
	if err != nil {
		return nil, err
	}
	orders, err := t.queryOrdersContext(ctx, "accountActiveOrders", url.Values{"market_id": {strconv.Itoa(int(market.MarketID))}})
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
	return t.queryOrdersContext(context.Background(), endpoint, params)
}

func (t *LighterTraderV2) queryOrdersContext(ctx context.Context, endpoint string, params url.Values) ([]OrderResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := t.ensureAuthToken(); err != nil {
		return nil, err
	}
	params.Set("account_index", strconv.FormatInt(t.accountIndex, 10))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.baseURL+"/api/v1/"+endpoint+"?"+params.Encode(), nil)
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

// cancelOrderContext 撤销单个订单；orderID 可以是数字 order_index 或 tx_hash 字符串。
func (t *LighterTraderV2) cancelOrderContext(ctx context.Context, symbol, orderID string) error {
	if t.txClient == nil {
		return fmt.Errorf("TxClient not initialized")
	}
	marketIndexU16, err := t.getMarketIndex(symbol)
	if err != nil {
		return fmt.Errorf("failed to get market index: %w", err)
	}
	marketIndex := int64(marketIndexU16)
	orderIndex, err := strconv.ParseInt(orderID, 10, 64)
	if err != nil {
		orderIndex, err = t.getOrderIndexByTxHashContext(ctx, symbol, orderID)
		if err != nil {
			return fmt.Errorf("failed to get order index from tx_hash: %w", err)
		}
	}
	txReq := &types.CancelOrderTxReq{MarketIndex: marketIndex, Index: orderIndex}
	nonce := int64(-1)
	apiKeyIdx := t.apiKeyIndex
	tx, err := t.txClient.GetCancelOrderTransaction(txReq, &types.TransactOpts{
		FromAccountIndex: &t.accountIndex, ApiKeyIndex: &apiKeyIdx, Nonce: &nonce,
	})
	if err != nil {
		return fmt.Errorf("failed to sign cancel order: %w", err)
	}
	txInfo, err := tx.GetTxInfo()
	if err != nil {
		return fmt.Errorf("failed to get tx info: %w", err)
	}
	if _, err := t.submitTx(ctx, int(tx.GetTxType()), txInfo); err != nil {
		return fmt.Errorf("failed to submit cancel order: %w", err)
	}
	logger.Infof("✓ LIGHTER 订单已撤销 - ID：%s", orderID)
	return nil
}

func (t *LighterTraderV2) getOrderIndexByTxHash(symbol, txHash string) (int64, error) {
	return t.getOrderIndexByTxHashContext(context.Background(), symbol, txHash)
}

func (t *LighterTraderV2) getOrderIndexByTxHashContext(ctx context.Context, symbol, txHash string) (int64, error) {
	orders, err := t.getActiveOrdersContext(ctx, symbol)
	if err != nil {
		return 0, fmt.Errorf("failed to get active orders: %w", err)
	}
	for _, order := range orders {
		if order.OrderID == txHash {
			return order.OrderIndex, nil
		}
	}
	return 0, fmt.Errorf("order not found with tx_hash: %s (may already be filled or cancelled)", txHash)
}
