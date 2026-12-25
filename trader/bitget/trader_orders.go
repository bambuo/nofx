package bitget

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	tradingdomain "nofx/domain/trading"
	"nofx/logger"
)

type bitgetOrderRequest struct {
	Symbol      string `json:"symbol"`
	ProductType string `json:"productType"`
	MarginMode  string `json:"marginMode"`
	MarginCoin  string `json:"marginCoin"`
	Side        string `json:"side"`
	OrderType   string `json:"orderType"`
	Size        string `json:"size"`
	ClientOID   string `json:"clientOid"`
	Price       string `json:"price,omitempty"`
	Force       string `json:"force,omitempty"`
	ReduceOnly  string `json:"reduceOnly,omitempty"`
}

type bitgetPlanOrderRequest struct {
	PlanType     string `json:"planType"`
	Symbol       string `json:"symbol"`
	ProductType  string `json:"productType"`
	MarginMode   string `json:"marginMode"`
	MarginCoin   string `json:"marginCoin"`
	TriggerPrice string `json:"triggerPrice"`
	TriggerType  string `json:"triggerType"`
	Side         string `json:"side"`
	TradeSide    string `json:"tradeSide"`
	OrderType    string `json:"orderType"`
	Size         string `json:"size"`
	HoldSide     string `json:"holdSide"`
	ClientOID    string `json:"clientOid"`
}

type bitgetCancelOrderRequest struct {
	Symbol      string `json:"symbol"`
	ProductType string `json:"productType"`
	MarginCoin  string `json:"marginCoin"`
	OrderID     string `json:"orderId"`
}

func bitgetOrderSide(value string) tradingdomain.OrderSide {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "sell":
		return tradingdomain.OrderSell
	default:
		return tradingdomain.OrderBuy
	}
}

func bitgetOrderType(value string) tradingdomain.OrderType {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "limit":
		return tradingdomain.OrderTypeLimit
	case "market":
		return tradingdomain.OrderTypeMarket
	case "take_profit_market", "takeprofit_market":
		return tradingdomain.OrderTypeTakeProfitMarket
	case "stop_market", "stopmarket":
		return tradingdomain.OrderTypeStopMarket
	default:
		return tradingdomain.OrderType(strings.ToUpper(strings.TrimSpace(value)))
	}
}

func bitgetPositionSide(posSide, holdSide string) tradingdomain.PositionSide {
	for _, candidate := range []string{posSide, holdSide} {
		if side, err := tradingdomain.ParsePositionSide(candidate); err == nil {
			return side
		}
	}
	return tradingdomain.PositionLong
}

func bitgetClientOID(key tradingdomain.IdempotencyKey) string {
	if value := strings.TrimSpace(key.String()); value != "" {
		return value
	}
	return genBitgetClientOid()
}

// SubmitOrder 提交市价或限价订单。
func (t *BitgetTrader) SubmitOrder(ctx context.Context, intent tradingdomain.OrderIntent) (tradingdomain.OrderReport, error) {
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
	switch intent.Type {
	case tradingdomain.OrderTypeMarket, tradingdomain.OrderTypeLimit:
	default:
		return base, fmt.Errorf("Bitget typed venue does not support order type %s", intent.Type)
	}
	if !intent.Side.Valid() {
		return base, fmt.Errorf("invalid order side %q", intent.Side)
	}
	symbol := t.convertSymbol(intent.Instrument.Symbol)
	quantity := intent.Quantity
	if intent.CloseAll || quantity.IsZero() {
		positions, err := t.Positions(ctx)
		if err != nil {
			return base, err
		}
		for _, pos := range positions {
			if strings.EqualFold(pos.Instrument.Symbol, symbol) && pos.Side == intent.PositionSide {
				quantity = pos.Quantity
				break
			}
		}
		if quantity.IsZero() {
			return base, fmt.Errorf("%s position not found for %s", intent.PositionSide, symbol)
		}
	}
	if intent.Type == tradingdomain.OrderTypeLimit && !intent.Price.IsPositive() {
		return base, fmt.Errorf("limit order requires a positive price")
	}
	formatted, err := t.FormatQuantity(ctx, intent.Instrument, quantity)
	if err != nil {
		return base, err
	}
	if strings.TrimSpace(formatted.Text) == "" {
		return base, fmt.Errorf("formatted quantity is empty")
	}

	if intent.Type == tradingdomain.OrderTypeMarket && intent.Effect == tradingdomain.EffectOpen {
		if cancelErr := t.CancelOrders(ctx, tradingdomain.CancelOrderRequest{
			Scope: tradingdomain.CancelAll, Instrument: intent.Instrument,
		}); cancelErr != nil {
			logger.Infof("  ⚠ 撤销旧挂单失败（可能原本就没有挂单）：%v", cancelErr)
		}
	}
	if intent.Leverage > 0 {
		if leverageErr := t.SetLeverage(ctx, intent.Instrument, intent.Leverage); leverageErr != nil {
			logger.Infof("  ⚠️ 设置杠杆失败：%v", leverageErr)
		}
	}

	orderType := "market"
	body := bitgetOrderRequest{
		Symbol: symbol, ProductType: "USDT-FUTURES", MarginMode: "crossed", MarginCoin: "USDT",
		Side: strings.ToLower(intent.Side.String()), OrderType: orderType, Size: formatted.Text,
		ClientOID: bitgetClientOID(intent.ClientOrderID),
	}
	if intent.Type == tradingdomain.OrderTypeLimit {
		orderType = "limit"
		body.OrderType = orderType
		body.Price = intent.Price.Decimal().StringFixed(8)
		force := "GTC"
		switch intent.TimeInForce {
		case tradingdomain.TimeInForceIOC:
			force = "IOC"
		case tradingdomain.TimeInForceFOK:
			force = "FOK"
		}
		if intent.PostOnly {
			force = "post_only"
		}
		body.Force = force
	}
	if intent.ReduceOnly {
		body.ReduceOnly = "YES"
	}

	data, err := t.doRequestContext(ctx, "POST", bitgetOrderPath, body)
	if err != nil {
		return base, fmt.Errorf("failed to submit %s order: %w", orderType, err)
	}
	var order struct {
		OrderID   string `json:"orderId"`
		ClientOID string `json:"clientOid"`
	}
	if err := json.Unmarshal(data, &order); err != nil {
		return base, fmt.Errorf("failed to parse order response: %w", err)
	}
	report, err := bitgetAcceptedReport(base, order.OrderID, order.ClientOID, formatted)
	if err != nil {
		return base, err
	}
	t.clearCache()
	return report, nil
}

func bitgetAcceptedReport(base tradingdomain.OrderReport, orderID, responseClientOID string, formatted tradingdomain.FormattedQuantity) (tradingdomain.OrderReport, error) {
	orderID = strings.TrimSpace(orderID)
	if orderID == "" {
		return base, fmt.Errorf("missing order ID for %s", base.Instrument.Symbol)
	}
	report := base
	report.VenueOrderID = orderID
	if clientID, err := tradingdomain.NewIdempotencyKey(responseClientOID); err == nil {
		report.ClientOrderID = clientID
	}
	if !formatted.Value.IsZero() {
		report.RequestedQuantity, _ = tradingdomain.NewQuantity(formatted.Value)
	}
	if base.Effect == tradingdomain.EffectClose {
		// 旧适配器在交易所受理平仓后立即返回终态；成交记录由后续对账更新。
		report.State = tradingdomain.OrderFilled
	} else {
		report.State = tradingdomain.OrderOpen
	}
	report.ObservedAt = time.Now().UTC()
	return report, nil
}

// Order 查询订单状态。
func (t *BitgetTrader) Order(ctx context.Context, instrument tradingdomain.InstrumentID, orderID string) (tradingdomain.OrderReport, error) {
	symbol := t.convertSymbol(instrument.Symbol)
	params := url.Values{"symbol": {symbol}, "productType": {"USDT-FUTURES"}, "orderId": {orderID}}
	data, err := t.doRequestContext(ctx, "GET", "/api/v2/mix/order/detail", params)
	if err != nil {
		return tradingdomain.OrderReport{}, fmt.Errorf("failed to get order status: %w", err)
	}
	var order struct {
		OrderID    string `json:"orderId"`
		ClientOID  string `json:"clientOid"`
		State      string `json:"state"`
		PriceAvg   string `json:"priceAvg"`
		Price      string `json:"price"`
		Size       string `json:"size"`
		BaseVolume string `json:"baseVolume"`
		Fee        string `json:"fee"`
		Side       string `json:"side"`
		OrderType  string `json:"orderType"`
		CTime      string `json:"cTime"`
		UTime      string `json:"uTime"`
	}
	if err := json.Unmarshal(data, &order); err != nil {
		return tradingdomain.OrderReport{}, fmt.Errorf("failed to parse order detail: %w", err)
	}
	report := tradingdomain.OrderReport{
		VenueOrderID: orderID,
		Instrument:   instrument,
		Side:         bitgetOrderSide(order.Side),
		State:        tradingdomain.ParseOrderState(order.State),
		Commission:   tradingdomain.ZeroMoney("USDT"),
		ObservedAt:   time.Now().UTC(),
	}
	if order.State != "" && report.State == tradingdomain.OrderUnknown {
		report.Reason = order.State
	}
	if value := strings.TrimSpace(order.OrderID); value != "" {
		report.VenueOrderID = value
	}
	if key, err := tradingdomain.NewIdempotencyKey(order.ClientOID); err == nil {
		report.ClientOrderID = key
	}
	if avg, err := bitgetDecimal(order.PriceAvg); err != nil {
		return report, err
	} else if avg.IsPositive() {
		report.AverageFillPrice, _ = tradingdomain.NewPrice(avg)
	}
	if price, err := bitgetDecimal(order.Price); err != nil {
		return report, err
	} else if price.IsPositive() {
		report.LimitPrice, _ = tradingdomain.NewPrice(price)
	}
	if size, err := bitgetDecimal(order.Size); err != nil {
		return report, err
	} else if size.IsPositive() {
		report.RequestedQuantity, _ = tradingdomain.NewQuantity(size)
	}
	if filled, err := bitgetDecimal(order.BaseVolume); err != nil {
		return report, err
	} else if filled.IsPositive() {
		report.FilledQuantity, _ = tradingdomain.NewQuantity(filled)
	}
	if fee, err := bitgetDecimal(order.Fee); err != nil {
		return report, err
	} else if !fee.IsZero() {
		report.Commission = tradingdomain.NewMoney(fee.Neg(), "USDT")
	}
	return report, nil
}

// OrderByClientIndex 在 Bitget 上不支持按客户端序号查询。
func (t *BitgetTrader) OrderByClientIndex(context.Context, tradingdomain.InstrumentID, int64) (tradingdomain.OrderReport, error) {
	return tradingdomain.OrderReport{}, fmt.Errorf("client order index lookup is not supported by Bitget")
}

// OpenOrders 获取指定交易对象的全部挂单，包括计划单。
func (t *BitgetTrader) OpenOrders(ctx context.Context, instrument tradingdomain.InstrumentID) ([]tradingdomain.RestingOrder, error) {
	symbol := t.convertSymbol(instrument.Symbol)
	result := make([]tradingdomain.RestingOrder, 0)
	params := url.Values{"symbol": {symbol}, "productType": {"USDT-FUTURES"}}
	data, err := t.doRequestContext(ctx, "GET", bitgetPendingPath, params)
	if err != nil {
		logger.Warnf("[Bitget] 获取挂单失败：%v", err)
	} else if len(data) > 0 {
		var orders struct {
			EntrustedList []struct {
				OrderID   string `json:"orderId"`
				ClientOID string `json:"clientOid"`
				Symbol    string `json:"symbol"`
				Side      string `json:"side"`
				TradeSide string `json:"tradeSide"`
				PosSide   string `json:"posSide"`
				HoldSide  string `json:"holdSide"`
				OrderType string `json:"orderType"`
				Price     string `json:"price"`
				Size      string `json:"size"`
				State     string `json:"state"`
			} `json:"entrustedList"`
		}
		if err := json.Unmarshal(data, &orders); err != nil {
			return nil, fmt.Errorf("failed to parse Bitget open orders: %w", err)
		}
		for _, order := range orders.EntrustedList {
			price, err := bitgetDecimal(order.Price)
			if err != nil {
				return nil, err
			}
			quantity, err := bitgetDecimal(order.Size)
			if err != nil {
				return nil, err
			}
			priceValue, _ := tradingdomain.NewPrice(price)
			quantityValue, _ := tradingdomain.NewQuantity(quantity)
			resting := tradingdomain.RestingOrder{
				OrderID:      order.OrderID,
				Instrument:   instrument,
				Side:         bitgetOrderSide(order.Side),
				PositionSide: bitgetPositionSide(order.PosSide, order.HoldSide),
				Type:         bitgetOrderType(order.OrderType),
				Price:        priceValue,
				Quantity:     quantityValue,
				State:        tradingdomain.ParseOrderState(order.State),
			}
			if resting.State == tradingdomain.OrderUnknown {
				resting.State = tradingdomain.OrderOpen
			}
			if key, err := tradingdomain.NewIdempotencyKey(order.ClientOID); err == nil {
				resting.ClientOrderID = key
			}
			result = append(result, resting)
		}
	}

	planParams := url.Values{"productType": {"USDT-FUTURES"}, "planType": {"profit_loss"}}
	planData, err := t.doRequestContext(ctx, "GET", "/api/v2/mix/order/orders-plan-pending", planParams)
	if err != nil {
		logger.Warnf("[Bitget] 获取计划单失败：%v", err)
	} else if len(planData) > 0 {
		var plans struct {
			EntrustedList []struct {
				OrderID                 string `json:"orderId"`
				ClientOID               string `json:"clientOid"`
				Symbol                  string `json:"symbol"`
				Side                    string `json:"side"`
				PosSide                 string `json:"posSide"`
				HoldSide                string `json:"holdSide"`
				PlanType                string `json:"planType"`
				TriggerPrice            string `json:"triggerPrice"`
				StopLossTriggerPrice    string `json:"stopLossTriggerPrice"`
				StopSurplusTriggerPrice string `json:"stopSurplusTriggerPrice"`
				Size                    string `json:"size"`
				PlanStatus              string `json:"planStatus"`
			} `json:"entrustedList"`
		}
		if err := json.Unmarshal(planData, &plans); err != nil {
			return nil, fmt.Errorf("failed to parse Bitget plan orders: %w", err)
		}
		for _, order := range plans.EntrustedList {
			if symbol != "" && !strings.EqualFold(order.Symbol, symbol) {
				continue
			}
			triggerRaw := order.TriggerPrice
			orderType := tradingdomain.OrderTypeStopMarket
			if order.PlanType == "pos_profit" {
				orderType = tradingdomain.OrderTypeTakeProfitMarket
				if order.StopSurplusTriggerPrice != "" {
					triggerRaw = order.StopSurplusTriggerPrice
				}
			} else if order.StopLossTriggerPrice != "" {
				triggerRaw = order.StopLossTriggerPrice
			}
			trigger, err := bitgetDecimal(triggerRaw)
			if err != nil {
				return nil, err
			}
			quantity, err := bitgetDecimal(order.Size)
			if err != nil {
				return nil, err
			}
			triggerValue, _ := tradingdomain.NewPrice(trigger)
			quantityValue, _ := tradingdomain.NewQuantity(quantity)
			resting := tradingdomain.RestingOrder{
				OrderID:      order.OrderID,
				Instrument:   instrument,
				Side:         bitgetOrderSide(order.Side),
				PositionSide: bitgetPositionSide(order.PosSide, order.HoldSide),
				Type:         orderType,
				TriggerPrice: triggerValue,
				Quantity:     quantityValue,
				State:        tradingdomain.OrderOpen,
			}
			if key, err := tradingdomain.NewIdempotencyKey(order.ClientOID); err == nil {
				resting.ClientOrderID = key
			}
			result = append(result, resting)
		}
	}
	return result, nil
}

// SubmitProtection 提交止损或止盈计划单。
func (t *BitgetTrader) SubmitProtection(ctx context.Context, intent tradingdomain.ProtectionIntent) (tradingdomain.OrderReport, error) {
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
	if intent.PositionSide == tradingdomain.PositionLong {
		base.Side = tradingdomain.OrderSell
	} else if intent.PositionSide == tradingdomain.PositionShort {
		base.Side = tradingdomain.OrderBuy
	} else {
		return base, fmt.Errorf("invalid protection position side %q", intent.PositionSide)
	}
	symbol := t.convertSymbol(intent.Instrument.Symbol)
	formatted, err := t.FormatQuantity(ctx, intent.Instrument, intent.Quantity)
	if err != nil {
		return base, err
	}
	planType := "loss_plan"
	if intent.Kind == tradingdomain.ProtectionTakeProfit {
		planType = "profit_plan"
	} else if intent.Kind != tradingdomain.ProtectionStopLoss {
		return base, fmt.Errorf("invalid protection kind %q", intent.Kind)
	}
	holdSide := intent.PositionSide.String()
	body := bitgetPlanOrderRequest{
		PlanType: planType, Symbol: symbol, ProductType: "USDT-FUTURES", MarginMode: "crossed",
		MarginCoin: "USDT", TriggerPrice: intent.TriggerPrice.Decimal().StringFixed(8),
		TriggerType: "mark_price", Side: strings.ToLower(base.Side.String()), TradeSide: "close",
		OrderType: "market", Size: formatted.Text, HoldSide: holdSide,
		ClientOID: bitgetClientOID(intent.ClientOrderID),
	}
	data, err := t.doRequestContext(ctx, "POST", "/api/v2/mix/order/place-plan-order", body)
	if err != nil {
		return base, fmt.Errorf("failed to submit Bitget protection: %w", err)
	}
	var response struct {
		OrderID string `json:"orderId"`
	}
	if len(strings.TrimSpace(string(data))) > 0 && string(data) != "null" {
		if err := json.Unmarshal(data, &response); err != nil {
			return base, fmt.Errorf("failed to parse protection response: %w", err)
		}
	}
	base.VenueOrderID = strings.TrimSpace(response.OrderID)
	base.State = tradingdomain.OrderOpen
	if !formatted.Value.IsZero() {
		base.RequestedQuantity, _ = tradingdomain.NewQuantity(formatted.Value)
	}
	base.ObservedAt = time.Now().UTC()
	logger.Infof("  ✓ [Bitget] 保护单已设置：%s %s @ %s", symbol, intent.Kind, intent.TriggerPrice)
	return base, nil
}

func (t *BitgetTrader) cancelRegularOrder(ctx context.Context, instrument tradingdomain.InstrumentID, orderID string) error {
	symbol := t.convertSymbol(instrument.Symbol)
	body := bitgetCancelOrderRequest{Symbol: symbol, ProductType: "USDT-FUTURES", MarginCoin: "USDT", OrderID: orderID}
	if _, err := t.doRequestContext(ctx, "POST", bitgetCancelOrderPath, body); err != nil {
		return fmt.Errorf("failed to cancel Bitget order %s: %w", orderID, err)
	}
	return nil
}

func (t *BitgetTrader) cancelPlanOrders(ctx context.Context, instrument tradingdomain.InstrumentID, planType string) error {
	symbol := t.convertSymbol(instrument.Symbol)
	params := url.Values{"symbol": {symbol}, "productType": {"USDT-FUTURES"}, "planType": {planType}}
	data, err := t.doRequestContext(ctx, "GET", "/api/v2/mix/order/orders-plan-pending", params)
	if err != nil {
		return err
	}
	var orders struct {
		EntrustedList []struct {
			OrderID string `json:"orderId"`
		} `json:"entrustedList"`
	}
	if err := json.Unmarshal(data, &orders); err != nil {
		return err
	}
	for _, order := range orders.EntrustedList {
		body := bitgetCancelOrderRequest{Symbol: symbol, ProductType: "USDT-FUTURES", MarginCoin: "USDT", OrderID: order.OrderID}
		if _, err := t.doRequestContext(ctx, "POST", "/api/v2/mix/order/cancel-plan-order", body); err != nil {
			return fmt.Errorf("failed to cancel Bitget plan order %s: %w", order.OrderID, err)
		}
	}
	return nil
}

// CancelOrders 按作用域撤销订单。
func (t *BitgetTrader) CancelOrders(ctx context.Context, request tradingdomain.CancelOrderRequest) error {
	switch request.Scope {
	case tradingdomain.CancelSingle:
		if strings.TrimSpace(request.OrderID) == "" {
			return fmt.Errorf("single order cancellation requires an order ID")
		}
		return t.cancelRegularOrder(ctx, request.Instrument, request.OrderID)
	case tradingdomain.CancelStopLoss:
		return t.cancelPlanOrders(ctx, request.Instrument, "loss_plan")
	case tradingdomain.CancelTakeProfit:
		return t.cancelPlanOrders(ctx, request.Instrument, "profit_plan")
	case tradingdomain.CancelAllProtection:
		return t.cancelPlanOrders(ctx, request.Instrument, "profit_loss")
	case tradingdomain.CancelAll:
		symbol := t.convertSymbol(request.Instrument.Symbol)
		params := url.Values{"symbol": {symbol}, "productType": {"USDT-FUTURES"}}
		data, err := t.doRequestContext(ctx, "GET", bitgetPendingPath, params)
		if err != nil {
			return err
		}
		var orders struct {
			EntrustedList []struct {
				OrderID string `json:"orderId"`
			} `json:"entrustedList"`
		}
		if err := json.Unmarshal(data, &orders); err != nil {
			return err
		}
		for _, order := range orders.EntrustedList {
			if err := t.cancelRegularOrder(ctx, request.Instrument, order.OrderID); err != nil {
				return err
			}
		}
		if err := t.cancelPlanOrders(ctx, request.Instrument, "loss_plan"); err != nil {
			return err
		}
		return t.cancelPlanOrders(ctx, request.Instrument, "profit_plan")
	default:
		return fmt.Errorf("invalid cancel scope %q", request.Scope)
	}
}
