package bybit

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	tradingdomain "nofx/domain/trading"
	"nofx/logger"

	bybit "github.com/bybit-exchange/bybit.go.api"
)

func bybitOrderSide(value string) tradingdomain.OrderSide {
	if strings.EqualFold(strings.TrimSpace(value), "sell") {
		return tradingdomain.OrderSell
	}
	return tradingdomain.OrderBuy
}

func bybitPositionSideFromOrderSide(side tradingdomain.OrderSide) tradingdomain.PositionSide {
	if side == tradingdomain.OrderSell {
		return tradingdomain.PositionShort
	}
	return tradingdomain.PositionLong
}

func bybitOrderState(value string) tradingdomain.OrderState {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "filled":
		return tradingdomain.OrderFilled
	case "new", "created", "untriggered", "active":
		return tradingdomain.OrderOpen
	case "cancelled", "canceled", "rejected", "deactivated":
		return tradingdomain.OrderCanceled
	case "partiallyfilled", "partially_filled":
		return tradingdomain.OrderPartiallyFilled
	default:
		return tradingdomain.ParseOrderState(value)
	}
}

func bybitOrderType(value string) tradingdomain.OrderType {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "market":
		return tradingdomain.OrderTypeMarket
	case "limit":
		return tradingdomain.OrderTypeLimit
	case "stoploss", "stop", "partialstoploss":
		return tradingdomain.OrderTypeStopMarket
	case "takeprofit", "partialtakeprofit":
		return tradingdomain.OrderTypeTakeProfitMarket
	default:
		return tradingdomain.OrderType(strings.ToUpper(strings.TrimSpace(value)))
	}
}

func decodeBybitOrderID(result *bybit.ServerResponse) (string, error) {
	if result == nil {
		return "", fmt.Errorf("Bybit returned empty order response")
	}
	if result.RetCode != 0 {
		return "", fmt.Errorf("Bybit order failed: %s", result.RetMsg)
	}
	var data struct {
		OrderID string `json:"orderId"`
	}
	if err := decodeBybitResult(result.Result, &data); err != nil {
		return "", fmt.Errorf("Bybit order return format error: %w", err)
	}
	if strings.TrimSpace(data.OrderID) == "" {
		return "", fmt.Errorf("Bybit order response missing orderId")
	}
	return strings.TrimSpace(data.OrderID), nil
}

func bybitAcceptedReport(base tradingdomain.OrderReport, orderID string, submitted tradingdomain.Quantity) (tradingdomain.OrderReport, error) {
	orderID = strings.TrimSpace(orderID)
	if orderID == "" {
		return base, fmt.Errorf("missing Bybit order ID")
	}
	if !submitted.Decimal().IsPositive() {
		return base, fmt.Errorf("invalid submitted quantity %s", submitted)
	}
	report := base
	report.VenueOrderID = orderID
	report.RequestedQuantity = submitted
	report.State = tradingdomain.OrderOpen
	report.ObservedAt = time.Now().UTC()
	return report, nil
}

// SubmitOrder 提交市价或限价订单。
func (t *BybitTrader) SubmitOrder(ctx context.Context, intent tradingdomain.OrderIntent) (tradingdomain.OrderReport, error) {
	base := tradingdomain.OrderReport{
		ClientOrderID:     intent.ClientOrderID,
		Instrument:        intent.Instrument,
		Effect:            intent.Effect,
		PositionSide:      intent.PositionSide,
		Side:              intent.Side,
		State:             tradingdomain.OrderUnknown,
		RequestedQuantity: intent.Quantity,
		LimitPrice:        intent.Price,
		Commission:        tradingdomain.ZeroMoney("USDT"),
		ObservedAt:        time.Now().UTC(),
	}
	if intent.Type != tradingdomain.OrderTypeMarket && intent.Type != tradingdomain.OrderTypeLimit {
		return base, fmt.Errorf("Bybit typed venue supports market and limit orders only, got %s", intent.Type)
	}
	if !intent.Side.Valid() {
		return base, fmt.Errorf("invalid order side %q", intent.Side)
	}
	if intent.Effect == tradingdomain.EffectProtect {
		return base, fmt.Errorf("protective orders must use SubmitProtection")
	}
	symbol := intent.Instrument.Symbol
	if intent.Type == tradingdomain.OrderTypeMarket && intent.Effect == tradingdomain.EffectOpen {
		if err := t.CancelOrders(ctx, tradingdomain.CancelOrderRequest{
			Scope: tradingdomain.CancelAll, Instrument: intent.Instrument,
		}); err != nil {
			logger.Infof("⚠️ [Bybit] 撤销旧挂单失败：%v", err)
		}
	}
	if intent.Leverage > 0 {
		if err := t.SetLeverage(ctx, intent.Instrument, intent.Leverage); err != nil {
			logger.Infof("⚠️ [Bybit] 设置杠杆失败：%v", err)
		}
	}
	quantity := intent.Quantity
	if intent.Type == tradingdomain.OrderTypeMarket && intent.Effect == tradingdomain.EffectClose && (intent.CloseAll || quantity.IsZero()) {
		positions, err := t.Positions(ctx)
		if err != nil {
			return base, err
		}
		found := false
		for _, pos := range positions {
			if strings.EqualFold(pos.Instrument.Symbol, symbol) && pos.Side == intent.PositionSide {
				quantity = pos.Quantity
				found = true
				break
			}
		}
		if !found || quantity.IsZero() {
			return base, fmt.Errorf("no %s position to close for %s", intent.PositionSide, symbol)
		}
	}
	if quantity.IsZero() {
		return base, fmt.Errorf("order quantity must be greater than zero")
	}
	if intent.Type == tradingdomain.OrderTypeLimit && !intent.Price.IsPositive() {
		return base, fmt.Errorf("limit order requires positive price")
	}
	formatted, err := t.FormatQuantity(ctx, intent.Instrument, quantity)
	if err != nil {
		return base, err
	}
	if !formatted.Value.IsPositive() {
		return base, fmt.Errorf("formatted quantity %q is not positive", formatted.Text)
	}
	orderType := "Market"
	side := "Buy"
	if intent.Side == tradingdomain.OrderSell {
		side = "Sell"
	}
	request := bybitOrderParams{
		Category: "linear", Symbol: symbol, Side: side, OrderType: orderType,
		Qty: formatted.Text, PositionIdx: 0,
	}
	if intent.ClientOrderID != "" {
		request.OrderLinkID = intent.ClientOrderID.String()
	}
	if intent.Type == tradingdomain.OrderTypeLimit {
		orderType = "Limit"
		request.OrderType = orderType
		request.Price = intent.Price.Decimal().StringFixed(8)
		timeInForce := "GTC"
		if intent.PostOnly {
			timeInForce = "PostOnly"
		} else if intent.TimeInForce == tradingdomain.TimeInForceIOC {
			timeInForce = "IOC"
		} else if intent.TimeInForce == tradingdomain.TimeInForceFOK {
			timeInForce = "FOK"
		}
		request.TimeInForce = timeInForce
	}
	if intent.ReduceOnly {
		request.ReduceOnly = true
	}
	result, err := t.client.NewUtaBybitServiceWithParams(bybitParams(request)).PlaceOrder(ctx)
	if err != nil {
		return base, fmt.Errorf("Bybit %s order failed: %w", orderType, err)
	}
	orderID, err := decodeBybitOrderID(result)
	if err != nil {
		return base, err
	}
	t.clearCache()
	submitted, err := tradingdomain.NewQuantity(formatted.Value)
	if err != nil {
		return base, err
	}
	report, err := bybitAcceptedReport(base, orderID, submitted)
	if err != nil {
		return base, err
	}
	if intent.Type == tradingdomain.OrderTypeLimit {
		report.LimitPrice = intent.Price
	}
	return report, nil
}

// Order 查询订单状态。
func (t *BybitTrader) Order(ctx context.Context, instrument tradingdomain.InstrumentID, orderID string) (tradingdomain.OrderReport, error) {
	params := bybitParams(bybitOrderQueryParams{Category: "linear", Symbol: instrument.Symbol, OrderID: orderID})
	result, err := t.client.NewUtaBybitServiceWithParams(params).GetOrderHistory(ctx)
	if err != nil {
		return tradingdomain.OrderReport{}, fmt.Errorf("failed to get order status: %w", err)
	}
	if result.RetCode != 0 {
		return tradingdomain.OrderReport{}, fmt.Errorf("Bybit API error: %s", result.RetMsg)
	}
	var data struct {
		List []struct {
			OrderID     string `json:"orderId"`
			OrderLinkID string `json:"orderLinkId"`
			OrderStatus string `json:"orderStatus"`
			AvgPrice    string `json:"avgPrice"`
			CumExecQty  string `json:"cumExecQty"`
			CumExecFee  string `json:"cumExecFee"`
			Price       string `json:"price"`
			Qty         string `json:"qty"`
			Side        string `json:"side"`
		} `json:"list"`
	}
	if err := decodeBybitResult(result.Result, &data); err != nil {
		return tradingdomain.OrderReport{}, err
	}
	if len(data.List) == 0 {
		return tradingdomain.OrderReport{}, fmt.Errorf("order %s not found", orderID)
	}
	order := data.List[0]
	report := tradingdomain.OrderReport{
		VenueOrderID: orderID,
		Instrument:   instrument,
		Side:         bybitOrderSide(order.Side),
		State:        bybitOrderState(order.OrderStatus),
		Commission:   tradingdomain.ZeroMoney("USDT"),
		ObservedAt:   time.Now().UTC(),
	}
	if order.OrderID != "" {
		report.VenueOrderID = order.OrderID
	}
	if key, err := tradingdomain.NewIdempotencyKey(order.OrderLinkID); err == nil {
		report.ClientOrderID = key
	}
	if order.OrderStatus != "" && report.State == tradingdomain.OrderUnknown {
		report.Reason = order.OrderStatus
	}
	if avgRaw, err := bybitDecimal(order.AvgPrice); err != nil {
		return report, err
	} else if avgRaw.IsPositive() {
		report.AverageFillPrice, _ = tradingdomain.NewPrice(avgRaw)
	}
	if qtyRaw, err := bybitDecimal(order.Qty); err != nil {
		return report, err
	} else if qtyRaw.IsPositive() {
		report.RequestedQuantity, _ = tradingdomain.NewQuantity(qtyRaw)
	}
	if priceRaw, err := bybitDecimal(order.Price); err != nil {
		return report, err
	} else if priceRaw.IsPositive() {
		report.LimitPrice, _ = tradingdomain.NewPrice(priceRaw)
	}
	if filledRaw, err := bybitDecimal(order.CumExecQty); err != nil {
		return report, err
	} else if filledRaw.IsPositive() {
		report.FilledQuantity, _ = tradingdomain.NewQuantity(filledRaw)
	}
	if feeRaw, err := bybitDecimal(order.CumExecFee); err != nil {
		return report, err
	} else if !feeRaw.IsZero() {
		report.Commission = tradingdomain.NewMoney(feeRaw, "USDT")
	}
	return report, nil
}

// OrderByClientIndex 在 Bybit 上不支持按客户端序号查询。
func (t *BybitTrader) OrderByClientIndex(context.Context, tradingdomain.InstrumentID, int64) (tradingdomain.OrderReport, error) {
	return tradingdomain.OrderReport{}, fmt.Errorf("client order index lookup is not supported by Bybit")
}

// MarketPrice 获取市场价格。
func (t *BybitTrader) MarketPrice(ctx context.Context, instrument tradingdomain.InstrumentID) (tradingdomain.Price, error) {
	params := bybitParams(bybitTickerParams{Category: "linear", Symbol: instrument.Symbol})
	result, err := t.client.NewUtaBybitServiceWithParams(params).GetMarketTickers(ctx)
	if err != nil {
		return tradingdomain.Price{}, fmt.Errorf("failed to get market price: %w", err)
	}
	if result.RetCode != 0 {
		return tradingdomain.Price{}, fmt.Errorf("Bybit API error: %s", result.RetMsg)
	}
	var data struct {
		List []struct {
			LastPrice string `json:"lastPrice"`
		} `json:"list"`
	}
	if err := decodeBybitResult(result.Result, &data); err != nil {
		return tradingdomain.Price{}, err
	}
	if len(data.List) == 0 {
		return tradingdomain.Price{}, fmt.Errorf("price data not found for %s", instrument.Symbol)
	}
	price, err := bybitDecimal(data.List[0].LastPrice)
	if err != nil {
		return tradingdomain.Price{}, err
	}
	return tradingdomain.NewPrice(price)
}

// SetLeverage 设置杠杆。
func (t *BybitTrader) SetLeverage(ctx context.Context, instrument tradingdomain.InstrumentID, leverage int) error {
	if leverage <= 0 {
		return fmt.Errorf("leverage must be greater than zero")
	}
	params := bybitParams(bybitLeverageParams{
		Category: "linear", Symbol: instrument.Symbol,
		BuyLeverage: fmt.Sprintf("%d", leverage), SellLeverage: fmt.Sprintf("%d", leverage),
	})
	result, err := t.client.NewUtaBybitServiceWithParams(params).SetPositionLeverage(ctx)
	if err != nil {
		if strings.Contains(err.Error(), "leverage not modified") {
			return nil
		}
		return fmt.Errorf("failed to set leverage: %w", err)
	}
	if result.RetCode != 0 && result.RetCode != 110043 {
		return fmt.Errorf("failed to set leverage: %s", result.RetMsg)
	}
	return nil
}

// SetMarginMode 设置仓位保证金模式。
func (t *BybitTrader) SetMarginMode(ctx context.Context, instrument tradingdomain.InstrumentID, mode tradingdomain.MarginMode) error {
	tradeMode := 1
	switch mode {
	case tradingdomain.MarginCross:
		tradeMode = 0
	case tradingdomain.MarginIsolated:
	default:
		return fmt.Errorf("invalid Bybit margin mode %q", mode)
	}
	params := bybitParams(bybitMarginParams{Category: "linear", Symbol: instrument.Symbol, TradeMode: tradeMode})
	result, err := t.client.NewUtaBybitServiceWithParams(params).SwitchPositionMargin(ctx)
	if err != nil {
		if strings.Contains(err.Error(), "Cross/isolated margin mode is not modified") {
			return nil
		}
		return fmt.Errorf("failed to set margin mode: %w", err)
	}
	if result.RetCode != 0 && result.RetCode != 110026 {
		return fmt.Errorf("failed to set margin mode: %s", result.RetMsg)
	}
	return nil
}

// SubmitProtection 提交止损或止盈条件单。
func (t *BybitTrader) SubmitProtection(ctx context.Context, intent tradingdomain.ProtectionIntent) (tradingdomain.OrderReport, error) {
	base := tradingdomain.OrderReport{
		ClientOrderID:     intent.ClientOrderID,
		Instrument:        intent.Instrument,
		Effect:            tradingdomain.EffectProtect,
		PositionSide:      intent.PositionSide,
		State:             tradingdomain.OrderUnknown,
		RequestedQuantity: intent.Quantity,
		Commission:        tradingdomain.ZeroMoney("USDT"),
		ObservedAt:        time.Now().UTC(),
	}
	if intent.PositionSide != tradingdomain.PositionLong && intent.PositionSide != tradingdomain.PositionShort {
		return base, fmt.Errorf("invalid protection position side %q", intent.PositionSide)
	}
	if intent.Kind != tradingdomain.ProtectionStopLoss && intent.Kind != tradingdomain.ProtectionTakeProfit {
		return base, fmt.Errorf("invalid protection kind %q", intent.Kind)
	}
	currentPrice, err := t.MarketPrice(ctx, intent.Instrument)
	if err != nil {
		return base, err
	}
	side := tradingdomain.OrderSell
	if intent.PositionSide == tradingdomain.PositionShort {
		side = tradingdomain.OrderBuy
	}
	triggerDirection := 2
	if intent.Kind == tradingdomain.ProtectionStopLoss {
		if intent.TriggerPrice.Decimal().GreaterThan(currentPrice.Decimal()) {
			triggerDirection = 1
		}
	} else {
		triggerDirection = 1
		if intent.TriggerPrice.Decimal().LessThan(currentPrice.Decimal()) {
			triggerDirection = 2
		}
	}
	formatted, err := t.FormatQuantity(ctx, intent.Instrument, intent.Quantity)
	if err != nil {
		return base, err
	}
	if !formatted.Value.IsPositive() {
		return base, fmt.Errorf("protection quantity %s is not positive", intent.Quantity)
	}
	request := bybitOrderParams{
		Category: "linear", Symbol: intent.Instrument.Symbol,
		Side:      map[tradingdomain.OrderSide]string{tradingdomain.OrderBuy: "Buy", tradingdomain.OrderSell: "Sell"}[side],
		OrderType: "Market", Qty: formatted.Text, TriggerPrice: intent.TriggerPrice.Decimal().String(),
		TriggerDirection: triggerDirection, TriggerBy: "LastPrice", ReduceOnly: true,
	}
	if intent.ClientOrderID != "" {
		request.OrderLinkID = intent.ClientOrderID.String()
	}
	result, err := t.client.NewUtaBybitServiceWithParams(bybitParams(request)).PlaceOrder(ctx)
	if err != nil {
		return base, fmt.Errorf("failed to submit Bybit protection: %w", err)
	}
	orderID, err := decodeBybitOrderID(result)
	if err != nil {
		return base, err
	}
	base.Side = side
	base.VenueOrderID = orderID
	base.RequestedQuantity, _ = tradingdomain.NewQuantity(formatted.Value)
	base.State = tradingdomain.OrderOpen
	base.ObservedAt = time.Now().UTC()
	return base, nil
}

type bybitOrderRow struct {
	OrderID       string `json:"orderId"`
	OrderLinkID   string `json:"orderLinkId"`
	Symbol        string `json:"symbol"`
	Side          string `json:"side"`
	OrderType     string `json:"orderType"`
	StopOrderType string `json:"stopOrderType"`
	Price         string `json:"price"`
	Qty           string `json:"qty"`
	TriggerPrice  string `json:"triggerPrice"`
	OrderStatus   string `json:"orderStatus"`
}

func (t *BybitTrader) fetchOpenOrderRows(ctx context.Context, instrument tradingdomain.InstrumentID, orderFilter string) ([]bybitOrderRow, error) {
	request := bybitOpenOrderParams{Category: "linear", Symbol: instrument.Symbol}
	if orderFilter != "" {
		request.OrderFilter = orderFilter
	}
	result, err := t.client.NewUtaBybitServiceWithParams(bybitParams(request)).GetOpenOrders(ctx)
	if err != nil {
		return nil, err
	}
	if result.RetCode != 0 {
		return nil, nil
	}
	var data struct {
		List []bybitOrderRow `json:"list"`
	}
	if err := decodeBybitResult(result.Result, &data); err != nil {
		return nil, err
	}
	return data.List, nil
}

// OpenOrders 获取现货永续的普通挂单和条件单。
func (t *BybitTrader) OpenOrders(ctx context.Context, instrument tradingdomain.InstrumentID) ([]tradingdomain.RestingOrder, error) {
	regular, err := t.fetchOpenOrderRows(ctx, instrument, "Order")
	if err != nil {
		return nil, fmt.Errorf("failed to get Bybit open orders: %w", err)
	}
	stops, err := t.fetchOpenOrderRows(ctx, instrument, "StopOrder")
	if err != nil {
		return nil, fmt.Errorf("failed to get Bybit conditional orders: %w", err)
	}
	rows := append(regular, stops...)
	result := make([]tradingdomain.RestingOrder, 0, len(rows))
	for _, row := range rows {
		priceRaw, err := bybitDecimal(row.Price)
		if err != nil {
			return nil, err
		}
		triggerRaw, err := bybitDecimal(row.TriggerPrice)
		if err != nil {
			return nil, err
		}
		quantityRaw, err := bybitDecimal(row.Qty)
		if err != nil {
			return nil, err
		}
		price, _ := tradingdomain.NewPrice(priceRaw)
		trigger, _ := tradingdomain.NewPrice(triggerRaw)
		quantity, _ := tradingdomain.NewQuantity(quantityRaw.Abs())
		side := bybitOrderSide(row.Side)
		state := bybitOrderState(row.OrderStatus)
		if state == tradingdomain.OrderUnknown {
			state = tradingdomain.OrderOpen
		}
		resting := tradingdomain.RestingOrder{
			OrderID:      row.OrderID,
			Instrument:   instrument,
			Side:         side,
			PositionSide: bybitPositionSideFromOrderSide(side),
			Type:         bybitOrderType(row.OrderType),
			Price:        price,
			TriggerPrice: trigger,
			Quantity:     quantity,
			State:        state,
		}
		if row.StopOrderType != "" {
			resting.Type = bybitOrderType(row.StopOrderType)
		}
		if key, err := tradingdomain.NewIdempotencyKey(row.OrderLinkID); err == nil {
			resting.ClientOrderID = key
		}
		result = append(result, resting)
	}
	return result, nil
}

func (t *BybitTrader) cancelConditionalOrders(ctx context.Context, instrument tradingdomain.InstrumentID, kind tradingdomain.ProtectionKind) error {
	rows, err := t.fetchOpenOrderRows(ctx, instrument, "StopOrder")
	if err != nil {
		return fmt.Errorf("failed to get conditional orders: %w", err)
	}
	for _, row := range rows {
		stopType := strings.ToLower(row.StopOrderType)
		isStopLoss := stopType == "stoploss" || stopType == "stop" || stopType == "partialstoploss"
		isTakeProfit := stopType == "takeprofit" || stopType == "partialtakeprofit"
		if kind == tradingdomain.ProtectionStopLoss && !isStopLoss {
			continue
		}
		if kind == tradingdomain.ProtectionTakeProfit && !isTakeProfit {
			continue
		}
		if row.OrderID == "" {
			continue
		}
		cancelParams := bybitParams(bybitCancelOrderParams{Category: "linear", Symbol: instrument.Symbol, OrderID: row.OrderID})
		if result, err := t.client.NewUtaBybitServiceWithParams(cancelParams).CancelOrder(ctx); err != nil {
			logger.Infof("⚠️ [Bybit] 撤销条件单 %s 失败：%v", row.OrderID, err)
		} else if result != nil && result.RetCode != 0 {
			logger.Infof("⚠️ [Bybit] 撤销条件单 %s 失败：%s", row.OrderID, result.RetMsg)
		}
	}
	return nil
}

// CancelOrders 按作用域撤销订单。
func (t *BybitTrader) CancelOrders(ctx context.Context, request tradingdomain.CancelOrderRequest) error {
	switch request.Scope {
	case tradingdomain.CancelSingle:
		if strings.TrimSpace(request.OrderID) == "" {
			return fmt.Errorf("single order cancellation requires an order ID")
		}
		params := bybitParams(bybitCancelOrderParams{Category: "linear", Symbol: request.Instrument.Symbol, OrderID: request.OrderID})
		result, err := t.client.NewUtaBybitServiceWithParams(params).CancelOrder(ctx)
		if err != nil {
			return fmt.Errorf("failed to cancel Bybit order: %w", err)
		}
		if result.RetCode != 0 {
			return fmt.Errorf("Bybit cancel order failed: %s", result.RetMsg)
		}
		return nil
	case tradingdomain.CancelStopLoss:
		return t.cancelConditionalOrders(ctx, request.Instrument, tradingdomain.ProtectionStopLoss)
	case tradingdomain.CancelTakeProfit:
		return t.cancelConditionalOrders(ctx, request.Instrument, tradingdomain.ProtectionTakeProfit)
	case tradingdomain.CancelAllProtection:
		return t.cancelConditionalOrders(ctx, request.Instrument, "")
	case tradingdomain.CancelAll:
		params := bybitParams(bybitCancelOrderParams{Category: "linear", Symbol: request.Instrument.Symbol})
		if _, err := t.client.NewUtaBybitServiceWithParams(params).CancelAllOrders(ctx); err != nil {
			return fmt.Errorf("failed to cancel all Bybit orders: %w", err)
		}
		return t.cancelConditionalOrders(ctx, request.Instrument, "")
	default:
		return fmt.Errorf("invalid cancel scope %q", request.Scope)
	}
}

// OrderBook 获取指定交易对象的订单簿。
func (t *BybitTrader) OrderBook(ctx context.Context, instrument tradingdomain.InstrumentID, depth int) (tradingdomain.OrderBook, error) {
	if depth <= 0 {
		depth = 25
	}
	url := fmt.Sprintf("https://api.bybit.com/v5/market/orderbook?category=linear&symbol=%s&limit=%d", instrument.Symbol, depth)
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return tradingdomain.OrderBook{}, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return tradingdomain.OrderBook{}, fmt.Errorf("failed to get order book: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return tradingdomain.OrderBook{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return tradingdomain.OrderBook{}, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(body))
	}
	var result struct {
		RetCode int    `json:"retCode"`
		RetMsg  string `json:"retMsg"`
		Result  struct {
			B [][]string `json:"b"`
			A [][]string `json:"a"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return tradingdomain.OrderBook{}, fmt.Errorf("failed to parse order book: %w", err)
	}
	if result.RetCode != 0 {
		return tradingdomain.OrderBook{}, fmt.Errorf("Bybit get orderbook failed: %s", result.RetMsg)
	}
	convert := func(rows [][]string) ([]tradingdomain.PriceLevel, error) {
		levels := make([]tradingdomain.PriceLevel, 0, len(rows))
		for _, row := range rows {
			if len(row) < 2 {
				continue
			}
			priceRaw, err := bybitDecimal(row[0])
			if err != nil {
				return nil, err
			}
			quantityRaw, err := bybitDecimal(row[1])
			if err != nil {
				return nil, err
			}
			price, err := tradingdomain.NewPrice(priceRaw)
			if err != nil {
				return nil, err
			}
			quantity, err := tradingdomain.NewQuantity(quantityRaw)
			if err != nil {
				return nil, err
			}
			levels = append(levels, tradingdomain.PriceLevel{Price: price, Quantity: quantity})
		}
		return levels, nil
	}
	book := tradingdomain.OrderBook{Instrument: instrument}
	if book.Bids, err = convert(result.Result.B); err != nil {
		return book, err
	}
	if book.Asks, err = convert(result.Result.A); err != nil {
		return book, err
	}
	return book, nil
}
