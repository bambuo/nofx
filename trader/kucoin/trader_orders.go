package kucoin

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	tradingdomain "nofx/domain/trading"
	"nofx/logger"

	"github.com/shopspring/decimal"
)

func timeNowUnixNano() int64 { return time.Now().UnixNano() }

func kucoinOrderSide(value string) tradingdomain.OrderSide {
	if strings.EqualFold(strings.TrimSpace(value), "sell") {
		return tradingdomain.OrderSell
	}
	return tradingdomain.OrderBuy
}

func kucoinOrderType(value string) tradingdomain.OrderType {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "market":
		return tradingdomain.OrderTypeMarket
	case "limit":
		return tradingdomain.OrderTypeLimit
	case "stop_market":
		return tradingdomain.OrderTypeStopMarket
	case "take_profit_market":
		return tradingdomain.OrderTypeTakeProfitMarket
	default:
		return tradingdomain.OrderType(strings.ToUpper(strings.TrimSpace(value)))
	}
}

func kucoinOrderState(value string) tradingdomain.OrderState {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "done":
		return tradingdomain.OrderFilled
	case "cancelled", "canceled":
		return tradingdomain.OrderCanceled
	case "open", "active", "new":
		return tradingdomain.OrderOpen
	case "partially_filled", "partial":
		return tradingdomain.OrderPartiallyFilled
	default:
		return tradingdomain.ParseOrderState(value)
	}
}

type kucoinOrderRequest struct {
	ClientOID   string `json:"clientOid"`
	Symbol      string `json:"symbol"`
	Side        string `json:"side"`
	Type        string `json:"type"`
	Size        int64  `json:"size"`
	Leverage    string `json:"leverage,omitempty"`
	Price       string `json:"price,omitempty"`
	TimeInForce string `json:"timeInForce,omitempty"`
	PostOnly    bool   `json:"postOnly,omitempty"`
	ReduceOnly  bool   `json:"reduceOnly"`
	MarginMode  string `json:"marginMode"`
	CloseOrder  bool   `json:"closeOrder,omitempty"`
}

type kucoinProtectionRequest struct {
	ClientOID     string `json:"clientOid"`
	Symbol        string `json:"symbol"`
	Side          string `json:"side"`
	Type          string `json:"type"`
	Size          int64  `json:"size"`
	Stop          string `json:"stop"`
	StopPriceType string `json:"stopPriceType"`
	StopPrice     string `json:"stopPrice"`
	ReduceOnly    bool   `json:"reduceOnly"`
	CloseOrder    bool   `json:"closeOrder"`
}

func kucoinLimitPrice(price tradingdomain.Price, tick float64) (string, error) {
	if !price.IsPositive() {
		return "", fmt.Errorf("KuCoin limit order requires a positive price")
	}
	if tick <= 0 || math.IsNaN(tick) || math.IsInf(tick, 0) {
		return price.Decimal().String(), nil
	}
	precision, err := tradingdomain.NewPrecisionFromStep(decimal.NewFromFloat(tick))
	if err != nil {
		return "", err
	}
	aligned := precision.Align(price.Decimal(), tradingdomain.RoundNearest)
	if !aligned.IsPositive() {
		return "", fmt.Errorf("KuCoin limit price rounds below one tick")
	}
	return precision.Format(aligned), nil
}

func kucoinOrderTimeInForce(value tradingdomain.TimeInForce, postOnly bool) (string, error) {
	if postOnly && value == tradingdomain.TimeInForceIOC {
		return "", fmt.Errorf("KuCoin post-only order cannot use IOC")
	}
	switch value {
	case "", tradingdomain.TimeInForceGTC:
		return "GTC", nil
	case tradingdomain.TimeInForceIOC:
		return "IOC", nil
	case tradingdomain.TimeInForceFOK:
		return "FOK", nil
	default:
		return "", tradingdomain.UnsupportedCapability("kucoin", tradingdomain.CapabilityDerivativeOrder, fmt.Sprintf("unsupported time in force %s", value))
	}
}

// SubmitOrder 提交 KuCoin 市价或限价合约订单。
func (t *KuCoinTrader) SubmitOrder(ctx context.Context, intent tradingdomain.OrderIntent) (tradingdomain.OrderReport, error) {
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
	if !intent.Side.Valid() {
		return base, fmt.Errorf("invalid order side %q", intent.Side)
	}
	if intent.Effect == tradingdomain.EffectProtect {
		return base, tradingdomain.UnsupportedCapability(intent.Instrument.Venue, tradingdomain.CapabilityDerivativeOrder, "protective orders must use ProtectionManager")
	}
	symbol := intent.Instrument.Symbol
	if intent.Effect == tradingdomain.EffectOpen {
		if err := t.CancelOrders(ctx, tradingdomain.CancelOrderRequest{
			Scope: tradingdomain.CancelAll, Instrument: intent.Instrument,
		}); err != nil {
			logger.Infof("  ⚠ 撤销旧挂单失败（可能原本就没有挂单）：%v", err)
		}
		if intent.Leverage > 0 {
			if err := t.SetLeverage(ctx, intent.Instrument, intent.Leverage); err != nil {
				logger.Infof("⚠️ 设置杠杆失败：%v", err)
			}
		}
	}
	contract, err := t.getContractContext(ctx, symbol)
	if err != nil {
		return base, fmt.Errorf("failed to get contract: %w", err)
	}
	quantity := intent.Quantity
	marginMode := "CROSS"
	if t.configuredMarginMode(intent.Instrument.Symbol) == tradingdomain.MarginIsolated {
		marginMode = "ISOLATED"
	}
	if intent.Effect == tradingdomain.EffectClose {
		t.InvalidatePositionCache()
		positions, err := t.Positions(ctx)
		if err != nil {
			return base, fmt.Errorf("failed to get positions: %w", err)
		}
		found := false
		for _, pos := range positions {
			if t.convertSymbol(pos.Instrument.Symbol) != t.convertSymbol(symbol) || pos.Side != intent.PositionSide {
				continue
			}
			actual := pos.Quantity
			if quantity.IsZero() || quantity.Decimal().GreaterThan(actual.Decimal()) {
				quantity = actual
			}
			if t.positionMarginMode(pos.Instrument, pos.Side) == tradingdomain.MarginIsolated {
				marginMode = "ISOLATED"
			}
			found = true
			break
		}
		if !found || quantity.IsZero() {
			return base, fmt.Errorf("no %s position found for %s on KuCoin", intent.PositionSide, symbol)
		}
	}
	if quantity.IsZero() {
		return base, fmt.Errorf("order quantity must be greater than zero")
	}
	lots, err := kucoinLotsForContract(quantity.Decimal(), contract)
	if err != nil {
		return base, fmt.Errorf("failed to calculate lots: %w", err)
	}
	multiplier, err := kucoinDecimal(strconv.FormatFloat(contract.Multiplier, 'f', -1, 64))
	if err != nil {
		return base, err
	}
	submittedDecimal := decimal.NewFromInt(lots).Mul(multiplier)
	submitted, err := tradingdomain.NewQuantity(submittedDecimal)
	if err != nil {
		return base, err
	}
	base.RequestedQuantity = submitted

	kcSymbol := t.convertSymbol(symbol)
	body := kucoinOrderRequest{
		ClientOID: kucoinClientOID(intent.ClientOrderID, "nfx"),
		Symbol:    kcSymbol, Side: strings.ToLower(intent.Side.String()), Type: strings.ToLower(intent.Type.String()), Size: lots,
		ReduceOnly: intent.Effect == tradingdomain.EffectClose, MarginMode: marginMode,
	}
	if intent.Type == tradingdomain.OrderTypeLimit {
		price, err := kucoinLimitPrice(intent.Price, contract.TickSize)
		if err != nil {
			return base, err
		}
		body.Price = price
		timeInForce, err := kucoinOrderTimeInForce(intent.TimeInForce, intent.PostOnly)
		if err != nil {
			return base, err
		}
		body.TimeInForce, body.PostOnly = timeInForce, intent.PostOnly
	}
	if intent.Effect == tradingdomain.EffectOpen {
		if marginMode == "ISOLATED" {
			leverage := intent.Leverage
			if leverage <= 0 {
				leverage = 1
			}
			body.Leverage = strconv.Itoa(leverage)
		}
	} else {
		body.CloseOrder = intent.Type == tradingdomain.OrderTypeMarket
	}
	data, err := t.doRequestContext(ctx, "POST", kucoinOrderPath, body)
	if err != nil {
		return base, fmt.Errorf("failed to submit KuCoin order: %w", err)
	}
	var response struct {
		OrderID string `json:"orderId"`
	}
	if err := json.Unmarshal(data, &response); err != nil {
		return base, fmt.Errorf("failed to parse order response: %w", err)
	}
	if strings.TrimSpace(response.OrderID) == "" {
		return base, fmt.Errorf("missing order ID for %s", symbol)
	}
	report := base
	report.VenueOrderID = strings.TrimSpace(response.OrderID)
	logger.Infof("✓ KuCoin 已提交订单：%s lots=%d orderId=%s", symbol, lots, report.VenueOrderID)
	return t.openOrderAcknowledgement(ctx, report, submitted)
}

// openOrderAcknowledgement 表示订单已受理。探测一次订单状态，
// 仅在终态且成交量不超过受理数量时提升为终态回执。
func (t *KuCoinTrader) openOrderAcknowledgement(ctx context.Context, base tradingdomain.OrderReport, submitted tradingdomain.Quantity) (tradingdomain.OrderReport, error) {
	base.State = tradingdomain.OrderOpen
	base.RequestedQuantity = submitted
	status, err := t.Order(ctx, base.Instrument, base.VenueOrderID)
	if err != nil {
		return base, nil
	}
	limit := submitted.Decimal().Mul(decimal.RequireFromString("1.000000001"))
	if (status.State == tradingdomain.OrderFilled || status.State == tradingdomain.OrderCanceled) &&
		status.HasFill() && status.FilledQuantity.Decimal().LessThanOrEqual(limit) {
		base.State = status.State
		base.FilledQuantity = status.FilledQuantity
		if status.AverageFillPrice.IsPositive() {
			base.AverageFillPrice = status.AverageFillPrice
		}
	}
	base.ObservedAt = time.Now().UTC()
	return base, nil
}

// Order 查询订单状态。
func (t *KuCoinTrader) Order(ctx context.Context, instrument tradingdomain.InstrumentID, orderID string) (tradingdomain.OrderReport, error) {
	path := fmt.Sprintf("%s/%s", kucoinOrderPath, orderID)
	data, err := t.doRequestContext(ctx, "GET", path, nil)
	if err != nil {
		return tradingdomain.OrderReport{}, fmt.Errorf("failed to get order status: %w", err)
	}
	var order struct {
		ID           string      `json:"id"`
		Symbol       string      `json:"symbol"`
		Status       string      `json:"status"`
		DealAvgPrice json.Number `json:"dealAvgPrice"`
		Price        string      `json:"price"`
		DealSize     int64       `json:"dealSize"`
		Size         int64       `json:"size"`
		Fee          json.Number `json:"fee"`
		Side         string      `json:"side"`
	}
	if err := json.Unmarshal(data, &order); err != nil {
		return tradingdomain.OrderReport{}, err
	}
	contract, err := t.getContractContext(ctx, instrument.Symbol)
	if err != nil {
		return tradingdomain.OrderReport{}, fmt.Errorf("failed to get contract for order fill: %w", err)
	}
	multiplier, err := kucoinDecimal(strconv.FormatFloat(contract.Multiplier, 'f', -1, 64))
	if err != nil {
		return tradingdomain.OrderReport{}, err
	}
	currency := tradingdomain.ParseCurrency(contract.QuoteCurrency)
	if currency == tradingdomain.CurrencyUnknown {
		currency = "USDT"
	}
	report := tradingdomain.OrderReport{
		VenueOrderID: orderID,
		Instrument:   instrument,
		Side:         kucoinOrderSide(order.Side),
		State:        kucoinOrderState(order.Status),
		Commission:   tradingdomain.ZeroMoney(currency),
		ObservedAt:   time.Now().UTC(),
	}
	if order.ID != "" {
		report.VenueOrderID = order.ID
	}
	if order.Status != "" && report.State == tradingdomain.OrderUnknown {
		report.Reason = order.Status
	}
	avgRaw, err := kucoinNumber(order.DealAvgPrice)
	if err != nil {
		return report, err
	}
	if avgRaw.IsPositive() {
		report.AverageFillPrice, _ = tradingdomain.NewPrice(avgRaw)
	}
	if order.Price != "" {
		priceRaw, err := kucoinDecimal(order.Price)
		if err != nil {
			return report, err
		}
		if priceRaw.IsPositive() {
			report.LimitPrice, _ = tradingdomain.NewPrice(priceRaw)
		}
	}
	if order.Size > 0 {
		report.RequestedQuantity, _ = tradingdomain.NewQuantity(decimal.NewFromInt(order.Size).Mul(multiplier))
	}
	if order.DealSize < 0 {
		return report, fmt.Errorf("invalid negative deal size %d", order.DealSize)
	}
	if order.DealSize > 0 {
		report.FilledQuantity, _ = tradingdomain.NewQuantity(decimal.NewFromInt(order.DealSize).Mul(multiplier))
	}
	feeRaw, err := kucoinNumber(order.Fee)
	if err != nil {
		return report, err
	}
	if !feeRaw.IsZero() {
		report.Commission = tradingdomain.NewMoney(feeRaw, currency)
	}
	return report, nil
}

// SubmitProtection 提交止损或止盈条件单。
func (t *KuCoinTrader) SubmitProtection(ctx context.Context, intent tradingdomain.ProtectionIntent) (tradingdomain.OrderReport, error) {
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
	if intent.Kind != tradingdomain.ProtectionStopLoss && intent.Kind != tradingdomain.ProtectionTakeProfit {
		return base, fmt.Errorf("invalid protection kind %q", intent.Kind)
	}
	if intent.PositionSide != tradingdomain.PositionLong && intent.PositionSide != tradingdomain.PositionShort {
		return base, fmt.Errorf("invalid protection position side %q", intent.PositionSide)
	}
	contract, err := t.getContractContext(ctx, intent.Instrument.Symbol)
	if err != nil {
		return base, fmt.Errorf("failed to get contract: %w", err)
	}
	lots, err := kucoinLotsForContract(intent.Quantity.Decimal(), contract)
	if err != nil {
		return base, fmt.Errorf("failed to calculate lots: %w", err)
	}
	multiplier, err := kucoinDecimal(strconv.FormatFloat(contract.Multiplier, 'f', -1, 64))
	if err != nil {
		return base, err
	}
	base.RequestedQuantity, _ = tradingdomain.NewQuantity(decimal.NewFromInt(lots).Mul(multiplier))
	side := tradingdomain.OrderSell
	stop := "down"
	if intent.PositionSide == tradingdomain.PositionShort {
		side = tradingdomain.OrderBuy
		stop = "up"
	}
	if intent.Kind == tradingdomain.ProtectionTakeProfit {
		if stop == "down" {
			stop = "up"
		} else {
			stop = "down"
		}
	}
	prefix := "nfxsl"
	if intent.Kind == tradingdomain.ProtectionTakeProfit {
		prefix = "nfxtp"
	}
	body := kucoinProtectionRequest{
		ClientOID: kucoinClientOID(intent.ClientOrderID, prefix), Symbol: t.convertSymbol(intent.Instrument.Symbol),
		Side: strings.ToLower(side.String()), Type: "market", Size: lots, Stop: stop,
		StopPriceType: "MP", StopPrice: intent.TriggerPrice.Decimal().StringFixed(8), ReduceOnly: true, CloseOrder: true,
	}
	data, err := t.doRequestContext(ctx, "POST", kucoinStopOrderPath, body)
	if err != nil {
		return base, fmt.Errorf("failed to submit KuCoin protection: %w", err)
	}
	if len(strings.TrimSpace(string(data))) > 0 && string(data) != "null" {
		var response struct {
			OrderID string `json:"orderId"`
			ID      string `json:"id"`
		}
		if err := json.Unmarshal(data, &response); err != nil {
			return base, fmt.Errorf("failed to parse protection response: %w", err)
		}
		base.VenueOrderID = response.OrderID
		if base.VenueOrderID == "" {
			base.VenueOrderID = response.ID
		}
	}
	base.Side = side
	base.State = tradingdomain.OrderSubmitted
	base.ObservedAt = time.Now().UTC()
	logger.Infof("✓ KuCoin %s 已设置：%s", intent.Kind, intent.Instrument.Symbol)
	return base, nil
}

type kucoinStopOrder struct {
	ID        string `json:"id"`
	ClientOID string `json:"clientOid"`
	Stop      string `json:"stop"`
	Side      string `json:"side"`
}

func decodeKuCoinStopOrders(data []byte) ([]kucoinStopOrder, error) {
	var response struct {
		Items []kucoinStopOrder `json:"items"`
	}
	if err := json.Unmarshal(data, &response); err == nil && len(response.Items) > 0 {
		return response.Items, nil
	}
	var items []kucoinStopOrder
	if err := json.Unmarshal(data, &items); err != nil {
		return nil, err
	}
	return items, nil
}

func (t *KuCoinTrader) cancelStopOrdersByType(ctx context.Context, instrument tradingdomain.InstrumentID, kind tradingdomain.ProtectionKind) error {
	kcSymbol := t.convertSymbol(instrument.Symbol)
	path := fmt.Sprintf("%s?symbol=%s", kucoinStopOrderPath, kcSymbol)
	data, err := t.doRequestContext(ctx, "GET", path, nil)
	if err != nil {
		return err
	}
	orders, err := decodeKuCoinStopOrders(data)
	if err != nil {
		return err
	}
	for _, order := range orders {
		side := strings.ToLower(order.Side)
		stop := strings.ToLower(order.Stop)
		isStopLoss := (side == "sell" && stop == "down") || (side == "buy" && stop == "up")
		isTakeProfit := (side == "sell" && stop == "up") || (side == "buy" && stop == "down")
		if !isStopLoss && !isTakeProfit {
			clientOID := strings.ToLower(order.ClientOID)
			isStopLoss = strings.Contains(clientOID, "sl")
			isTakeProfit = strings.Contains(clientOID, "tp")
		}
		if kind == tradingdomain.ProtectionStopLoss && !isStopLoss {
			continue
		}
		if kind == tradingdomain.ProtectionTakeProfit && !isTakeProfit {
			continue
		}
		cancelPath := fmt.Sprintf("%s/%s", kucoinCancelStopPath, order.ID)
		if _, err := t.doRequestContext(ctx, "DELETE", cancelPath, nil); err != nil {
			logger.Warnf("撤销条件单 %s 失败：%v", order.ID, err)
		}
	}
	return nil
}

// CancelOrders 按作用域撤销订单。
func (t *KuCoinTrader) CancelOrders(ctx context.Context, request tradingdomain.CancelOrderRequest) error {
	kcSymbol := t.convertSymbol(request.Instrument.Symbol)
	switch request.Scope {
	case tradingdomain.CancelSingle:
		if strings.TrimSpace(request.OrderID) == "" {
			return fmt.Errorf("single order cancellation requires an order ID")
		}
		path := fmt.Sprintf("%s/%s", kucoinCancelOrderPath, request.OrderID)
		if _, err := t.doRequestContext(ctx, "DELETE", path, nil); err != nil {
			return fmt.Errorf("failed to cancel KuCoin order %s: %w", request.OrderID, err)
		}
		return nil
	case tradingdomain.CancelStopLoss:
		return t.cancelStopOrdersByType(ctx, request.Instrument, tradingdomain.ProtectionStopLoss)
	case tradingdomain.CancelTakeProfit:
		return t.cancelStopOrdersByType(ctx, request.Instrument, tradingdomain.ProtectionTakeProfit)
	case tradingdomain.CancelAllProtection:
		path := fmt.Sprintf("%s?symbol=%s", kucoinCancelStopPath, kcSymbol)
		if _, err := t.doRequestContext(ctx, "DELETE", path, nil); err != nil {
			if containsAny(err.Error(), "not found", "400100") {
				return nil
			}
			return err
		}
		return nil
	case tradingdomain.CancelAll:
		path := fmt.Sprintf("%s?symbol=%s", kucoinCancelOrderPath, kcSymbol)
		if _, err := t.doRequestContext(ctx, "DELETE", path, nil); err != nil && !strings.Contains(err.Error(), "not found") {
			logger.Warnf("撤销普通订单失败：%v", err)
		}
		stopPath := fmt.Sprintf("%s?symbol=%s", kucoinCancelStopPath, kcSymbol)
		if _, err := t.doRequestContext(ctx, "DELETE", stopPath, nil); err != nil {
			if !containsAny(err.Error(), "not found", "400100") {
				logger.Warnf("撤销条件单失败：%v", err)
			}
		}
		return nil
	default:
		return fmt.Errorf("invalid cancel scope %q", request.Scope)
	}
}

// OpenOrders 获取指定交易对象的未成交挂单和条件单。
func (t *KuCoinTrader) OpenOrders(ctx context.Context, instrument tradingdomain.InstrumentID) ([]tradingdomain.RestingOrder, error) {
	kcSymbol := t.convertSymbol(instrument.Symbol)
	contract, err := t.getContractContext(ctx, instrument.Symbol)
	if err != nil {
		return nil, fmt.Errorf("failed to get contract: %w", err)
	}
	multiplier, err := kucoinDecimal(strconv.FormatFloat(contract.Multiplier, 'f', -1, 64))
	if err != nil {
		return nil, err
	}
	price := fmt.Sprintf("%s?symbol=%s&status=active", kucoinOrderPath, kcSymbol)
	data, err := t.doRequestContext(ctx, "GET", price, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get open orders: %w", err)
	}
	type rawOrder struct {
		ID     string `json:"id"`
		Symbol string `json:"symbol"`
		Side   string `json:"side"`
		Type   string `json:"type"`
		Price  string `json:"price"`
		Size   int64  `json:"size"`
	}
	var response struct {
		Items []rawOrder `json:"items"`
	}
	if err := json.Unmarshal(data, &response); err != nil || len(response.Items) == 0 {
		var items []rawOrder
		if altErr := json.Unmarshal(data, &items); altErr == nil {
			response.Items = items
		} else if err != nil {
			return nil, err
		}
	}
	result := make([]tradingdomain.RestingOrder, 0, len(response.Items))
	for _, item := range response.Items {
		positionSide := tradingdomain.PositionLong
		if strings.EqualFold(item.Side, "sell") {
			positionSide = tradingdomain.PositionShort
		}
		priceRaw, err := kucoinDecimal(item.Price)
		if err != nil {
			return nil, err
		}
		priceValue, _ := tradingdomain.NewPrice(priceRaw)
		quantity, _ := tradingdomain.NewQuantity(decimal.NewFromInt(item.Size).Mul(multiplier))
		result = append(result, tradingdomain.RestingOrder{
			OrderID:      item.ID,
			Instrument:   instrument,
			Side:         kucoinOrderSide(item.Side),
			PositionSide: positionSide,
			Type:         kucoinOrderType(item.Type),
			Price:        priceValue,
			Quantity:     quantity,
			State:        tradingdomain.OrderOpen,
		})
	}
	stopPath := fmt.Sprintf("%s?symbol=%s", kucoinStopOrderPath, kcSymbol)
	stopData, err := t.doRequestContext(ctx, "GET", stopPath, nil)
	if err == nil {
		type rawStopOrder struct {
			ID        string `json:"id"`
			Symbol    string `json:"symbol"`
			Side      string `json:"side"`
			StopPrice string `json:"stopPrice"`
			Size      int64  `json:"size"`
		}
		var stopResponse struct {
			Items []rawStopOrder `json:"items"`
		}
		if json.Unmarshal(stopData, &stopResponse) == nil || len(stopResponse.Items) == 0 {
			var items []rawStopOrder
			if json.Unmarshal(stopData, &items) == nil && len(items) > 0 {
				stopResponse.Items = items
			}
		}
		for _, item := range stopResponse.Items {
			positionSide := tradingdomain.PositionLong
			if strings.EqualFold(item.Side, "sell") {
				positionSide = tradingdomain.PositionShort
			}
			stopRaw, err := kucoinDecimal(item.StopPrice)
			if err != nil {
				return nil, err
			}
			stopValue, _ := tradingdomain.NewPrice(stopRaw)
			quantity, _ := tradingdomain.NewQuantity(decimal.NewFromInt(item.Size).Mul(multiplier))
			result = append(result, tradingdomain.RestingOrder{
				OrderID:      item.ID,
				Instrument:   instrument,
				Side:         kucoinOrderSide(item.Side),
				PositionSide: positionSide,
				Type:         tradingdomain.OrderTypeStopMarket,
				TriggerPrice: stopValue,
				Quantity:     quantity,
				State:        tradingdomain.OrderOpen,
			})
		}
	}
	return result, nil
}

// ClosedPnL 获取已平仓仓位的 PnL 记录。
func (t *KuCoinTrader) ClosedPnL(ctx context.Context, query tradingdomain.ClosedPnLQuery) ([]tradingdomain.ClosedPnL, error) {
	limit := query.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 100 {
		limit = 100
	}
	path := fmt.Sprintf("/api/v1/history-positions?status=CLOSE&limit=%d", limit)
	if !query.Since.IsZero() {
		path += fmt.Sprintf("&from=%d", query.Since.UnixMilli())
	}
	data, err := t.doRequestContext(ctx, "GET", path, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get closed PnL: %w", err)
	}
	var response struct {
		DataList []struct {
			Symbol         string      `json:"symbol"`
			OpenPrice      json.Number `json:"avgEntryPrice"`
			ClosePrice     json.Number `json:"avgClosePrice"`
			Qty            int64       `json:"qty"`
			RealisedPnl    json.Number `json:"realisedGrossCost"`
			CloseTime      int64       `json:"closeTime"`
			OpenTime       int64       `json:"openTime"`
			PositionID     string      `json:"id"`
			CloseType      string      `json:"type"`
			Leverage       int         `json:"leverage"`
			SettleCurrency string      `json:"settleCurrency"`
		} `json:"dataList"`
	}
	if err := json.Unmarshal(data, &response); err != nil {
		return nil, fmt.Errorf("failed to parse closed PnL: %w", err)
	}
	records := make([]tradingdomain.ClosedPnL, 0, len(response.DataList))
	for _, item := range response.DataList {
		symbol := t.convertSymbolBack(item.Symbol)
		instrument, err := tradingdomain.NewInstrumentID("kucoin", symbol)
		if err != nil {
			return nil, err
		}
		side := tradingdomain.PositionLong
		qty := item.Qty
		if qty < 0 {
			side = tradingdomain.PositionShort
			qty = -qty
		}
		multiplier := decimal.NewFromInt(1)
		if contract, contractErr := t.getContractContext(ctx, symbol); contractErr == nil && contract.Multiplier > 0 {
			multiplier = decimal.NewFromFloat(contract.Multiplier)
		}
		quantity, _ := tradingdomain.NewQuantity(decimal.NewFromInt(qty).Mul(multiplier))
		entryRaw, err := kucoinNumber(item.OpenPrice)
		if err != nil {
			return nil, err
		}
		exitRaw, err := kucoinNumber(item.ClosePrice)
		if err != nil {
			return nil, err
		}
		realizedRaw, err := kucoinNumber(item.RealisedPnl)
		if err != nil {
			return nil, err
		}
		entry, _ := tradingdomain.NewPrice(entryRaw)
		exitPrice, _ := tradingdomain.NewPrice(exitRaw)
		currency := tradingdomain.ParseCurrency(item.SettleCurrency)
		if currency == tradingdomain.CurrencyUnknown {
			currency = "USDT"
		}
		closeType := "unknown"
		switch strings.ToUpper(item.CloseType) {
		case "CLOSE", "MANUAL":
			closeType = "manual"
		case "STOP", "STOPLOSS":
			closeType = "stop_loss"
		case "TAKEPROFIT", "TP":
			closeType = "take_profit"
		case "LIQUIDATION", "LIQ", "ADL":
			closeType = "liquidation"
		}
		records = append(records, tradingdomain.ClosedPnL{
			Instrument:   instrument,
			PositionSide: side,
			EntryPrice:   entry,
			ExitPrice:    exitPrice,
			Quantity:     quantity,
			RealizedPnL:  tradingdomain.NewMoney(realizedRaw, currency),
			Commission:   tradingdomain.ZeroMoney(currency),
			Leverage:     item.Leverage,
			OpenedAt:     time.UnixMilli(item.OpenTime).UTC(),
			ClosedAt:     time.UnixMilli(item.CloseTime).UTC(),
			CloseType:    closeType,
		})
	}
	return records, nil
}

func baseDealQuantity(lots int64, multiplier float64) (float64, error) {
	if lots < 0 || !(multiplier > 0) || math.IsNaN(multiplier) || math.IsInf(multiplier, 0) {
		return 0, fmt.Errorf("invalid fill: %d lots with multiplier %v", lots, multiplier)
	}
	return float64(lots) * multiplier, nil
}
