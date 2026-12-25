package aster

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	tradingdomain "nofx/domain/trading"
	"nofx/logger"

	"github.com/shopspring/decimal"
)

// 激进限价模拟市价单：买入略高于、卖出略低于当前价，同时将滑点限制在 1%。
const (
	aggressiveBuyPriceFactor  = "1.01"
	aggressiveSellPriceFactor = "0.99"
)

type asterFlexString string

func (f *asterFlexString) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		*f = ""
		return nil
	}
	if trimmed[0] == '"' {
		var value string
		if err := json.Unmarshal(trimmed, &value); err != nil {
			return err
		}
		*f = asterFlexString(value)
		return nil
	}
	*f = asterFlexString(string(trimmed))
	return nil
}

func (f asterFlexString) String() string { return strings.TrimSpace(string(f)) }

type asterOrderResponse struct {
	OrderID       asterFlexString `json:"orderId"`
	ClientOrderID string          `json:"clientOrderId"`
	Symbol        string          `json:"symbol"`
	Status        string          `json:"status"`
	Side          string          `json:"side"`
	Type          string          `json:"type"`
	OrigQty       asterFlexString `json:"origQty"`
	ExecutedQty   asterFlexString `json:"executedQty"`
	AvgPrice      asterFlexString `json:"avgPrice"`
	Price         asterFlexString `json:"price"`
	StopPrice     asterFlexString `json:"stopPrice"`
	PositionSide  string          `json:"positionSide"`
}

func asterOrderSide(value string) tradingdomain.OrderSide {
	if strings.EqualFold(strings.TrimSpace(value), "sell") {
		return tradingdomain.OrderSell
	}
	return tradingdomain.OrderBuy
}

func asterOrderType(value string) tradingdomain.OrderType {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "market":
		return tradingdomain.OrderTypeMarket
	case "limit":
		return tradingdomain.OrderTypeLimit
	case "stop_market", "stop":
		return tradingdomain.OrderTypeStopMarket
	case "take_profit_market", "take_profit":
		return tradingdomain.OrderTypeTakeProfitMarket
	default:
		return tradingdomain.OrderType(strings.ToUpper(strings.TrimSpace(value)))
	}
}

func asterRestingPositionSide(orderType tradingdomain.OrderType, side tradingdomain.OrderSide) tradingdomain.PositionSide {
	if orderType == tradingdomain.OrderTypeStopMarket || orderType == tradingdomain.OrderTypeTakeProfitMarket {
		if side == tradingdomain.OrderSell {
			return tradingdomain.PositionLong
		}
		return tradingdomain.PositionShort
	}
	if side == tradingdomain.OrderSell {
		return tradingdomain.PositionShort
	}
	return tradingdomain.PositionLong
}

// executionResult 将 Aster IOC/市价回执转换为规范回执。IOC 余量过期但已有部分成交时，
// 仍然保留实际成交量并视为已完成的订单回执；零成交视为错误。
func executionResult(base tradingdomain.OrderReport, response asterOrderResponse) (tradingdomain.OrderReport, error) {
	report := base
	if id := response.OrderID.String(); id != "" {
		report.VenueOrderID = id
	}
	if response.ClientOrderID != "" {
		if key, err := tradingdomain.NewIdempotencyKey(response.ClientOrderID); err == nil {
			report.ClientOrderID = key
		}
	}
	if response.Symbol != "" {
		if instrument, err := tradingdomain.NewInstrumentID("aster", response.Symbol); err == nil {
			report.Instrument = instrument
		}
	}
	if response.Side != "" {
		report.Side = asterOrderSide(response.Side)
	}
	if origRaw, err := asterDecimal(response.OrigQty.String()); err == nil && origRaw.IsPositive() {
		report.RequestedQuantity, _ = tradingdomain.NewQuantity(origRaw)
	}
	status := strings.ToUpper(strings.TrimSpace(response.Status))
	report.ObservedAt = time.Now().UTC()
	if status == "NEW" || status == "OPEN" || status == "PENDING" || status == "" {
		report.State = tradingdomain.OrderOpen
		return report, nil
	}
	executedRaw, err := asterDecimal(response.ExecutedQty.String())
	if err != nil {
		return base, err
	}
	if !executedRaw.IsPositive() {
		return base, fmt.Errorf("Aster order %s ended %s without a confirmed fill", response.OrderID.String(), status)
	}
	report.FilledQuantity, _ = tradingdomain.NewQuantity(executedRaw)
	report.State = tradingdomain.OrderFilled
	if avgRaw, err := asterDecimal(response.AvgPrice.String()); err == nil && avgRaw.IsPositive() {
		report.AverageFillPrice, _ = tradingdomain.NewPrice(avgRaw)
	}
	return report, nil
}

// SubmitOrder 提交订单。市价意图使用带保护限价的 IOC 单模拟市价成交。
func (t *AsterTrader) SubmitOrder(ctx context.Context, intent tradingdomain.OrderIntent) (tradingdomain.OrderReport, error) {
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
	caps, capsErr := t.OrderCapabilities(ctx, intent.Instrument)
	if capsErr != nil {
		return base, capsErr
	}
	if err := caps.Validate(intent); err != nil {
		return base, err
	}
	if intent.Type != tradingdomain.OrderTypeMarket && intent.Type != tradingdomain.OrderTypeLimit {
		return base, fmt.Errorf("Aster typed venue supports market and limit orders only, got %s", intent.Type)
	}
	if !intent.Side.Valid() {
		return base, fmt.Errorf("invalid order side %q", intent.Side)
	}
	if intent.Effect == tradingdomain.EffectProtect {
		return base, tradingdomain.UnsupportedCapability(intent.Instrument.Venue, tradingdomain.CapabilityDerivativeOrder, "protective orders must use ProtectionManager")
	}
	symbol := intent.Instrument.Symbol
	if intent.Type == tradingdomain.OrderTypeMarket && intent.Effect == tradingdomain.EffectOpen {
		if err := t.CancelOrders(ctx, tradingdomain.CancelOrderRequest{
			Scope: tradingdomain.CancelAll, Instrument: intent.Instrument,
		}); err != nil {
			logger.Infof("  ⚠ 撤销挂单失败（继续开仓）：%v", err)
		}
	}
	if intent.Leverage > 0 && intent.Type == tradingdomain.OrderTypeMarket {
		if err := t.SetLeverage(ctx, intent.Instrument, intent.Leverage); err != nil {
			if strings.Contains(err.Error(), "-2030") {
				logger.Infof("  ⚠ 无法更改杠杆（已有仓位），继续使用当前杠杆：%v", err)
			} else if intent.Type == tradingdomain.OrderTypeMarket {
				return base, fmt.Errorf("failed to set leverage: %w", err)
			} else {
				logger.Infof("⚠️ Aster 设置杠杆失败：%v", err)
			}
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
			return base, fmt.Errorf("no %s position found for %s", intent.PositionSide, symbol)
		}
		logger.Infof("  📊 获取到%s仓位数量：%s", intent.PositionSide, quantity)
	}
	if quantity.IsZero() {
		return base, fmt.Errorf("order quantity must be greater than zero")
	}
	formattedQty, err := t.FormatQuantity(ctx, intent.Instrument, quantity)
	if err != nil {
		return base, err
	}
	if !formattedQty.Value.IsPositive() {
		return base, fmt.Errorf("formatted quantity %q is not positive", formattedQty.Text)
	}
	prec, err := t.getPrecision(symbol)
	if err != nil {
		return base, err
	}
	var limitPrice decimal.Decimal
	timeInForce := "GTC"
	if intent.Type == tradingdomain.OrderTypeLimit {
		limitPrice = intent.Price.Decimal()
		switch intent.TimeInForce {
		case tradingdomain.TimeInForceIOC:
			timeInForce = "IOC"
		case tradingdomain.TimeInForceFOK:
			timeInForce = "FOK"
		}
	} else {
		currentPrice, err := t.MarketPrice(ctx, intent.Instrument)
		if err != nil {
			return base, err
		}
		factor := aggressiveBuyPriceFactor
		if intent.Side == tradingdomain.OrderSell {
			factor = aggressiveSellPriceFactor
		}
		limitPrice = currentPrice.Decimal().Mul(decimal.RequireFromString(factor))
		timeInForce = "IOC"
	}
	if !limitPrice.IsPositive() {
		return base, fmt.Errorf("limit order requires positive price")
	}
	formattedPriceFloat, err := t.formatPrice(symbol, limitPrice.InexactFloat64())
	if err != nil {
		return base, err
	}
	priceStr := t.formatFloatWithPrecision(formattedPriceFloat, prec.PricePrecision)
	limitPrice, err = asterDecimal(priceStr)
	if err != nil {
		return base, err
	}
	base.LimitPrice, _ = tradingdomain.NewPrice(limitPrice)
	params := url.Values{
		"symbol":       {symbol},
		"positionSide": {"BOTH"},
		"type":         {"LIMIT"},
		"side":         {intent.Side.String()},
		"timeInForce":  {timeInForce},
		"quantity":     {formattedQty.Text},
		"price":        {priceStr},
	}
	if intent.ClientOrderID != "" {
		params.Set("newClientOrderId", intent.ClientOrderID.String())
	}
	body, err := t.requestContext(ctx, "POST", "/fapi/v3/order", params)
	if err != nil {
		return base, err
	}
	var response asterOrderResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return base, err
	}
	if response.Status == "" && response.OrderID.String() != "" {
		response.Status = "FILLED"
	}
	return executionResult(base, response)
}

// Order 查询订单状态。
func (t *AsterTrader) Order(ctx context.Context, instrument tradingdomain.InstrumentID, orderID string) (tradingdomain.OrderReport, error) {
	params := url.Values{"symbol": {instrument.Symbol}, "orderId": {orderID}}
	body, err := t.requestContext(ctx, "GET", "/fapi/v3/order", params)
	if err != nil {
		return tradingdomain.OrderReport{}, fmt.Errorf("failed to get order status: %w", err)
	}
	var response asterOrderResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return tradingdomain.OrderReport{}, fmt.Errorf("failed to parse order response: %w", err)
	}
	report := tradingdomain.OrderReport{
		VenueOrderID: orderID,
		Instrument:   instrument,
		Side:         asterOrderSide(response.Side),
		State:        tradingdomain.ParseOrderState(response.Status),
		Commission:   tradingdomain.ZeroMoney("USDT"),
		ObservedAt:   time.Now().UTC(),
	}
	if id := response.OrderID.String(); id != "" {
		report.VenueOrderID = id
	}
	if key, err := tradingdomain.NewIdempotencyKey(response.ClientOrderID); err == nil {
		report.ClientOrderID = key
	}
	if response.Status != "" && report.State == tradingdomain.OrderUnknown {
		report.Reason = response.Status
	}
	if raw, err := asterDecimal(response.OrigQty.String()); err != nil {
		return report, err
	} else if raw.IsPositive() {
		report.RequestedQuantity, _ = tradingdomain.NewQuantity(raw)
	}
	if raw, err := asterDecimal(response.ExecutedQty.String()); err != nil {
		return report, err
	} else if raw.IsPositive() {
		report.FilledQuantity, _ = tradingdomain.NewQuantity(raw)
	}
	if raw, err := asterDecimal(response.AvgPrice.String()); err != nil {
		return report, err
	} else if raw.IsPositive() {
		report.AverageFillPrice, _ = tradingdomain.NewPrice(raw)
	}
	if raw, err := asterDecimal(response.Price.String()); err != nil {
		return report, err
	} else if raw.IsPositive() {
		report.LimitPrice, _ = tradingdomain.NewPrice(raw)
	}
	return report, nil
}

func protectiveOrderParams(symbol, orderType, side, stopPrice, quantity string) url.Values {
	return url.Values{
		"symbol":       {symbol},
		"positionSide": {"BOTH"},
		"type":         {orderType},
		"side":         {side},
		"stopPrice":    {stopPrice},
		"quantity":     {quantity},
		"timeInForce":  {"GTC"},
		"reduceOnly":   {"true"},
	}
}

// SubmitProtection 提交止损或止盈条件单。
func (t *AsterTrader) SubmitProtection(ctx context.Context, intent tradingdomain.ProtectionIntent) (tradingdomain.OrderReport, error) {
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
	orderType := "STOP_MARKET"
	if intent.Kind == tradingdomain.ProtectionTakeProfit {
		orderType = "TAKE_PROFIT_MARKET"
	} else if intent.Kind != tradingdomain.ProtectionStopLoss {
		return base, fmt.Errorf("invalid protection kind %q", intent.Kind)
	}
	side := tradingdomain.OrderSell
	if intent.PositionSide == tradingdomain.PositionShort {
		side = tradingdomain.OrderBuy
	}
	prec, err := t.getPrecision(intent.Instrument.Symbol)
	if err != nil {
		return base, err
	}
	formattedQty, err := t.FormatQuantity(ctx, intent.Instrument, intent.Quantity)
	if err != nil {
		return base, err
	}
	formattedPrice, err := t.formatPrice(intent.Instrument.Symbol, intent.TriggerPrice.Decimal().InexactFloat64())
	if err != nil {
		return base, err
	}
	priceStr := t.formatFloatWithPrecision(formattedPrice, prec.PricePrecision)
	params := protectiveOrderParams(intent.Instrument.Symbol, orderType, side.String(), priceStr, formattedQty.Text)
	if intent.ClientOrderID != "" {
		params.Set("newClientOrderId", intent.ClientOrderID.String())
	}
	body, err := t.requestContext(ctx, "POST", "/fapi/v3/order", params)
	if err != nil {
		return base, err
	}
	base.Side = side
	base.State = tradingdomain.OrderSubmitted
	if len(bytes.TrimSpace(body)) > 0 && string(bytes.TrimSpace(body)) != "null" {
		var response asterOrderResponse
		if err := json.Unmarshal(body, &response); err != nil {
			return base, err
		}
		if id := response.OrderID.String(); id != "" {
			base.VenueOrderID = id
			base.State = tradingdomain.OrderOpen
		}
	}
	base.ObservedAt = time.Now().UTC()
	logger.Infof("  ✓ Aster %s 已设置：%s @ %s", intent.Kind, intent.Instrument.Symbol, priceStr)
	return base, nil
}

type asterOpenOrder struct {
	OrderID       asterFlexString `json:"orderId"`
	ClientOrderID string          `json:"clientOrderId"`
	Symbol        string          `json:"symbol"`
	Side          string          `json:"side"`
	PositionSide  string          `json:"positionSide"`
	Type          string          `json:"type"`
	Price         asterFlexString `json:"price"`
	StopPrice     asterFlexString `json:"stopPrice"`
	OrigQty       asterFlexString `json:"origQty"`
	Status        string          `json:"status"`
}

func (t *AsterTrader) fetchOpenOrders(ctx context.Context, instrument tradingdomain.InstrumentID) ([]asterOpenOrder, error) {
	body, err := t.requestContext(ctx, "GET", "/fapi/v3/openOrders", url.Values{"symbol": {instrument.Symbol}})
	if err != nil {
		return nil, fmt.Errorf("failed to get open orders: %w", err)
	}
	var orders []asterOpenOrder
	if err := json.Unmarshal(body, &orders); err != nil {
		return nil, fmt.Errorf("failed to parse open orders: %w", err)
	}
	return orders, nil
}

// OpenOrders 获取指定交易对象的全部挂单。
func (t *AsterTrader) OpenOrders(ctx context.Context, instrument tradingdomain.InstrumentID) ([]tradingdomain.RestingOrder, error) {
	orders, err := t.fetchOpenOrders(ctx, instrument)
	if err != nil {
		return nil, err
	}
	result := make([]tradingdomain.RestingOrder, 0, len(orders))
	for _, order := range orders {
		priceRaw, err := asterDecimal(order.Price.String())
		if err != nil {
			return nil, err
		}
		stopRaw, err := asterDecimal(order.StopPrice.String())
		if err != nil {
			return nil, err
		}
		qtyRaw, err := asterDecimal(order.OrigQty.String())
		if err != nil {
			return nil, err
		}
		price, _ := tradingdomain.NewPrice(priceRaw)
		stopPrice, _ := tradingdomain.NewPrice(stopRaw)
		quantity, _ := tradingdomain.NewQuantity(qtyRaw)
		side := asterOrderSide(order.Side)
		orderType := asterOrderType(order.Type)
		state := tradingdomain.ParseOrderState(order.Status)
		if state == tradingdomain.OrderUnknown {
			state = tradingdomain.OrderOpen
		}
		resting := tradingdomain.RestingOrder{
			OrderID:      order.OrderID.String(),
			Instrument:   instrument,
			Side:         side,
			PositionSide: asterRestingPositionSide(orderType, side),
			Type:         orderType,
			Price:        price,
			TriggerPrice: stopPrice,
			Quantity:     quantity,
			State:        state,
		}
		if key, err := tradingdomain.NewIdempotencyKey(order.ClientOrderID); err == nil {
			resting.ClientOrderID = key
		}
		result = append(result, resting)
	}
	logger.Infof("✓ ASTER GetOpenOrders：找到 %d 个 %s 的挂单", len(result), instrument.Symbol)
	return result, nil
}

func (t *AsterTrader) cancelOpenOrders(ctx context.Context, instrument tradingdomain.InstrumentID, scope tradingdomain.CancelScope) error {
	orders, err := t.fetchOpenOrders(ctx, instrument)
	if err != nil {
		return err
	}
	canceled := 0
	var cancelErr error
	for _, order := range orders {
		orderType := strings.ToUpper(order.Type)
		match := false
		switch scope {
		case tradingdomain.CancelStopLoss:
			match = orderType == "STOP_MARKET" || orderType == "STOP"
		case tradingdomain.CancelTakeProfit:
			match = orderType == "TAKE_PROFIT_MARKET" || orderType == "TAKE_PROFIT"
		case tradingdomain.CancelAllProtection:
			match = orderType == "STOP_MARKET" || orderType == "STOP" ||
				orderType == "TAKE_PROFIT_MARKET" || orderType == "TAKE_PROFIT"
		}
		if !match {
			continue
		}
		params := url.Values{"symbol": {instrument.Symbol}, "orderId": {order.OrderID.String()}}
		if _, err := t.requestContext(ctx, "DELETE", "/fapi/v3/order", params); err != nil {
			cancelErr = fmt.Errorf("order ID %s: %w", order.OrderID.String(), err)
			logger.Infof("  ⚠ 撤销订单 %s 失败：%v", order.OrderID.String(), err)
			continue
		}
		canceled++
	}
	if canceled == 0 && cancelErr != nil {
		return fmt.Errorf("failed to cancel Aster orders: %w", cancelErr)
	}
	if canceled == 0 {
		logger.Infof("  ℹ %s 没有需要撤销的指定订单", instrument.Symbol)
	} else {
		logger.Infof("  ✓ 已撤销 %d 个订单（标的：%s）", canceled, instrument.Symbol)
	}
	return nil
}

// CancelOrders 按作用域撤销订单。
func (t *AsterTrader) CancelOrders(ctx context.Context, request tradingdomain.CancelOrderRequest) error {
	switch request.Scope {
	case tradingdomain.CancelSingle:
		if strings.TrimSpace(request.OrderID) == "" {
			return fmt.Errorf("single order cancellation requires an order ID")
		}
		params := url.Values{"symbol": {request.Instrument.Symbol}, "orderId": {request.OrderID}}
		if _, err := t.requestContext(ctx, "DELETE", "/fapi/v3/order", params); err != nil {
			return fmt.Errorf("failed to cancel order %s: %w", request.OrderID, err)
		}
		return nil
	case tradingdomain.CancelStopLoss, tradingdomain.CancelTakeProfit, tradingdomain.CancelAllProtection:
		return t.cancelOpenOrders(ctx, request.Instrument, request.Scope)
	case tradingdomain.CancelAll:
		_, err := t.requestContext(ctx, "DELETE", "/fapi/v3/allOpenOrders", url.Values{"symbol": {request.Instrument.Symbol}})
		return err
	default:
		return fmt.Errorf("invalid cancel scope %q", request.Scope)
	}
}
