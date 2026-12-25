package binance

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	tradingdomain "nofx/domain/trading"
	"nofx/logger"

	"github.com/adshao/go-binance/v2/futures"
)

func binanceOrderSide(side futures.SideType) tradingdomain.OrderSide {
	if side == futures.SideTypeSell {
		return tradingdomain.OrderSell
	}
	return tradingdomain.OrderBuy
}

func binancePositionSide(side futures.PositionSideType, orderSide tradingdomain.OrderSide, orderType tradingdomain.OrderType) tradingdomain.PositionSide {
	switch side {
	case futures.PositionSideTypeLong:
		return tradingdomain.PositionLong
	case futures.PositionSideTypeShort:
		return tradingdomain.PositionShort
	}
	if orderType == tradingdomain.OrderTypeStopMarket || orderType == tradingdomain.OrderTypeTakeProfitMarket {
		if orderSide == tradingdomain.OrderSell {
			return tradingdomain.PositionLong
		}
		return tradingdomain.PositionShort
	}
	if orderSide == tradingdomain.OrderSell {
		return tradingdomain.PositionShort
	}
	return tradingdomain.PositionLong
}

func binanceOrderState(status string) tradingdomain.OrderState {
	state := tradingdomain.ParseOrderState(status)
	if state == tradingdomain.OrderUnknown && strings.Contains(strings.ToUpper(status), "EXPIRED") {
		return tradingdomain.OrderExpired
	}
	return state
}

func binanceOrderType(orderType string) tradingdomain.OrderType {
	switch strings.ToUpper(strings.TrimSpace(orderType)) {
	case "MARKET":
		return tradingdomain.OrderTypeMarket
	case "LIMIT":
		return tradingdomain.OrderTypeLimit
	case "STOP_MARKET", "STOP":
		return tradingdomain.OrderTypeStopMarket
	case "TAKE_PROFIT_MARKET", "TAKE_PROFIT":
		return tradingdomain.OrderTypeTakeProfitMarket
	default:
		return tradingdomain.OrderType(strings.ToUpper(strings.TrimSpace(orderType)))
	}
}

// marketOrderResult 保留交易所返回的实际成交量、均价与状态，而非根据请求推断执行情况。
func marketOrderResult(base tradingdomain.OrderReport, order *futures.CreateOrderResponse) (tradingdomain.OrderReport, error) {
	if order == nil {
		return base, fmt.Errorf("missing Binance order response")
	}
	report := base
	report.VenueOrderID = strconv.FormatInt(order.OrderID, 10)
	if order.Symbol != "" {
		if instrument, err := tradingdomain.NewInstrumentID("binance", order.Symbol); err == nil {
			report.Instrument = instrument
		}
	}
	report.Side = binanceOrderSide(order.Side)
	report.State = binanceOrderState(string(order.Status))
	if key, err := tradingdomain.NewIdempotencyKey(order.ClientOrderID); err == nil {
		report.ClientOrderID = key
	}
	if qty, err := binanceDecimal(order.OrigQuantity); err != nil {
		return base, err
	} else if qty.IsPositive() {
		report.RequestedQuantity, _ = tradingdomain.NewQuantity(qty)
	}
	if filled, err := binanceDecimal(order.ExecutedQuantity); err != nil {
		return base, err
	} else if !filled.IsNegative() {
		report.FilledQuantity, _ = tradingdomain.NewQuantity(filled)
	}
	if avg, err := binanceDecimal(order.AvgPrice); err != nil {
		return base, err
	} else if avg.IsPositive() {
		report.AverageFillPrice, _ = tradingdomain.NewPrice(avg)
	}
	if price, err := binanceDecimal(order.Price); err != nil {
		return base, err
	} else if price.IsPositive() {
		report.LimitPrice, _ = tradingdomain.NewPrice(price)
	}
	report.ObservedAt = time.Now().UTC()
	return report, nil
}

func binanceClientOrderID(key tradingdomain.IdempotencyKey) string {
	if value := strings.TrimSpace(key.String()); value != "" {
		return value
	}
	return getBrOrderID()
}

// SubmitOrder 提交市价或限价订单。
func (t *FuturesTrader) SubmitOrder(ctx context.Context, intent tradingdomain.OrderIntent) (tradingdomain.OrderReport, error) {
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
		return base, fmt.Errorf("Binance typed venue supports market and limit orders only, got %s", intent.Type)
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
			logger.Infof("  ⚠ 撤销旧挂单失败（可能原本就没有挂单）：%v", err)
		}
	}
	if intent.Leverage > 0 {
		if err := t.SetLeverage(ctx, intent.Instrument, intent.Leverage); err != nil {
			if intent.Type == tradingdomain.OrderTypeMarket {
				return base, err
			}
			logger.Warnf("设置杠杆失败：%v", err)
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
	}
	if quantity.IsZero() {
		return base, fmt.Errorf("order quantity must be greater than zero")
	}
	formatted, err := t.FormatQuantity(ctx, intent.Instrument, quantity)
	if err != nil {
		return base, err
	}
	if !formatted.Value.IsPositive() {
		return base, fmt.Errorf("formatted quantity %q is not positive", formatted.Text)
	}
	if intent.Type == tradingdomain.OrderTypeMarket && intent.Effect == tradingdomain.EffectOpen {
		if err := t.CheckMinNotional(ctx, intent.Instrument, formatted.Value); err != nil {
			return base, err
		}
	}
	var side futures.SideType
	var positionSide futures.PositionSideType
	if intent.Side == tradingdomain.OrderBuy {
		side = futures.SideTypeBuy
	} else {
		side = futures.SideTypeSell
	}
	if intent.PositionSide == tradingdomain.PositionShort {
		positionSide = futures.PositionSideTypeShort
	} else {
		positionSide = futures.PositionSideTypeLong
	}
	orderType := futures.OrderTypeMarket
	service := t.client.NewCreateOrderService().
		Symbol(symbol).
		Side(side).
		PositionSide(positionSide).
		Quantity(formatted.Text).
		NewClientOrderID(binanceClientOrderID(intent.ClientOrderID))
	if intent.Type == tradingdomain.OrderTypeLimit {
		if !intent.Price.IsPositive() {
			return base, fmt.Errorf("limit order requires positive price")
		}
		orderType = futures.OrderTypeLimit
		priceStr, err := t.formatPrice(ctx, symbol, intent.Price.Decimal())
		if err != nil {
			return base, err
		}
		timeInForce := futures.TimeInForceTypeGTC
		switch intent.TimeInForce {
		case tradingdomain.TimeInForceIOC:
			timeInForce = futures.TimeInForceTypeIOC
		case tradingdomain.TimeInForceFOK:
			timeInForce = futures.TimeInForceTypeFOK
		}
		if intent.PostOnly {
			timeInForce = futures.TimeInForceTypeGTX
		}
		service = service.Type(orderType).TimeInForce(timeInForce).Price(priceStr)
	} else {
		service = service.Type(orderType)
	}
	order, err := service.Do(ctx)
	if err != nil {
		return base, fmt.Errorf("failed to submit Binance order: %w", err)
	}
	return marketOrderResult(base, order)
}

// Order 查询订单状态。
func (t *FuturesTrader) Order(ctx context.Context, instrument tradingdomain.InstrumentID, orderID string) (tradingdomain.OrderReport, error) {
	orderIDInt, err := strconv.ParseInt(orderID, 10, 64)
	if err != nil {
		return tradingdomain.OrderReport{}, fmt.Errorf("invalid order ID: %s", orderID)
	}
	order, err := t.client.NewGetOrderService().Symbol(instrument.Symbol).OrderID(orderIDInt).Do(ctx)
	if err != nil {
		return tradingdomain.OrderReport{}, fmt.Errorf("failed to get order status: %w", err)
	}
	report := tradingdomain.OrderReport{
		VenueOrderID: orderID,
		Instrument:   instrument,
		Side:         binanceOrderSide(order.Side),
		State:        binanceOrderState(string(order.Status)),
		Commission:   tradingdomain.ZeroMoney("USDT"),
		ObservedAt:   time.Now().UTC(),
	}
	if order.OrderID != 0 {
		report.VenueOrderID = strconv.FormatInt(order.OrderID, 10)
	}
	if key, err := tradingdomain.NewIdempotencyKey(order.ClientOrderID); err == nil {
		report.ClientOrderID = key
	}
	if order.Status != "" && report.State == tradingdomain.OrderUnknown {
		report.Reason = string(order.Status)
	}
	if raw, err := binanceDecimal(order.OrigQuantity); err != nil {
		return report, err
	} else if raw.IsPositive() {
		report.RequestedQuantity, _ = tradingdomain.NewQuantity(raw)
	}
	if raw, err := binanceDecimal(order.ExecutedQuantity); err != nil {
		return report, err
	} else if !raw.IsNegative() {
		report.FilledQuantity, _ = tradingdomain.NewQuantity(raw)
	}
	if raw, err := binanceDecimal(order.AvgPrice); err != nil {
		return report, err
	} else if raw.IsPositive() {
		report.AverageFillPrice, _ = tradingdomain.NewPrice(raw)
	}
	if raw, err := binanceDecimal(order.Price); err != nil {
		return report, err
	} else if raw.IsPositive() {
		report.LimitPrice, _ = tradingdomain.NewPrice(raw)
	}
	return report, nil
}

// OpenOrders 获取指定交易对象的普通挂单和 Algo 条件单。
func (t *FuturesTrader) OpenOrders(ctx context.Context, instrument tradingdomain.InstrumentID) ([]tradingdomain.RestingOrder, error) {
	orders, err := t.client.NewListOpenOrdersService().Symbol(instrument.Symbol).Do(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get open orders: %w", err)
	}
	result := make([]tradingdomain.RestingOrder, 0, len(orders))
	for _, order := range orders {
		priceRaw, err := binanceDecimal(order.Price)
		if err != nil {
			return nil, err
		}
		stopRaw, err := binanceDecimal(order.StopPrice)
		if err != nil {
			return nil, err
		}
		qtyRaw, err := binanceDecimal(order.OrigQuantity)
		if err != nil {
			return nil, err
		}
		price, _ := tradingdomain.NewPrice(priceRaw)
		stopPrice, _ := tradingdomain.NewPrice(stopRaw)
		quantity, _ := tradingdomain.NewQuantity(qtyRaw)
		side := binanceOrderSide(order.Side)
		orderType := binanceOrderType(string(order.Type))
		state := binanceOrderState(string(order.Status))
		if state == tradingdomain.OrderUnknown {
			state = tradingdomain.OrderOpen
		}
		resting := tradingdomain.RestingOrder{
			OrderID:      strconv.FormatInt(order.OrderID, 10),
			Instrument:   instrument,
			Side:         side,
			PositionSide: binancePositionSide(order.PositionSide, side, orderType),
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
	algoOrders, err := t.client.NewListOpenAlgoOrdersService().Symbol(instrument.Symbol).Do(ctx)
	if err == nil {
		for _, algoOrder := range algoOrders {
			triggerRaw, err := binanceDecimal(algoOrder.TriggerPrice)
			if err != nil {
				return nil, err
			}
			qtyRaw, err := binanceDecimal(algoOrder.Quantity)
			if err != nil {
				return nil, err
			}
			triggerPrice, _ := tradingdomain.NewPrice(triggerRaw)
			quantity, _ := tradingdomain.NewQuantity(qtyRaw)
			side := binanceOrderSide(algoOrder.Side)
			orderType := binanceOrderType(string(algoOrder.OrderType))
			resting := tradingdomain.RestingOrder{
				OrderID:      strconv.FormatInt(algoOrder.AlgoId, 10),
				Instrument:   instrument,
				Side:         side,
				PositionSide: binancePositionSide(algoOrder.PositionSide, side, orderType),
				Type:         orderType,
				TriggerPrice: triggerPrice,
				Quantity:     quantity,
				State:        tradingdomain.OrderOpen,
			}
			if key, err := tradingdomain.NewIdempotencyKey(algoOrder.ClientAlgoId); err == nil {
				resting.ClientOrderID = key
			}
			result = append(result, resting)
		}
	}
	return result, nil
}

// SubmitProtection 使用 Algo Order API 提交止损或止盈单。
func (t *FuturesTrader) SubmitProtection(ctx context.Context, intent tradingdomain.ProtectionIntent) (tradingdomain.OrderReport, error) {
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
	var side futures.SideType
	var posSide futures.PositionSideType
	var algoType futures.AlgoOrderType
	switch intent.PositionSide {
	case tradingdomain.PositionLong:
		side = futures.SideTypeSell
		posSide = futures.PositionSideTypeLong
	case tradingdomain.PositionShort:
		side = futures.SideTypeBuy
		posSide = futures.PositionSideTypeShort
	default:
		return base, fmt.Errorf("invalid protection position side %q", intent.PositionSide)
	}
	switch intent.Kind {
	case tradingdomain.ProtectionStopLoss:
		algoType = futures.AlgoOrderTypeStopMarket
	case tradingdomain.ProtectionTakeProfit:
		algoType = futures.AlgoOrderTypeTakeProfitMarket
	default:
		return base, fmt.Errorf("invalid protection kind %q", intent.Kind)
	}
	response, err := t.client.NewCreateAlgoOrderService().
		Symbol(intent.Instrument.Symbol).
		Side(side).
		PositionSide(posSide).
		Type(algoType).
		TriggerPrice(intent.TriggerPrice.Decimal().StringFixed(8)).
		WorkingType(futures.WorkingTypeContractPrice).
		ClosePosition(true).
		ClientAlgoId(binanceClientOrderID(intent.ClientOrderID)).
		Do(ctx)
	if err != nil {
		return base, fmt.Errorf("failed to submit Binance protection: %w", err)
	}
	base.Side = binanceOrderSide(side)
	if response != nil && response.AlgoId != 0 {
		base.VenueOrderID = strconv.FormatInt(response.AlgoId, 10)
	}
	base.State = tradingdomain.OrderOpen
	base.ObservedAt = time.Now().UTC()
	return base, nil
}

func (t *FuturesTrader) cancelConditionalOrders(ctx context.Context, instrument tradingdomain.InstrumentID, kind tradingdomain.ProtectionKind) error {
	canceledCount := 0
	var cancelErrors []error
	orders, err := t.client.NewListOpenOrdersService().Symbol(instrument.Symbol).Do(ctx)
	if err == nil {
		for _, order := range orders {
			orderType := strings.ToUpper(string(order.Type))
			if !matchesBinanceProtection(kind, orderType) {
				continue
			}
			if _, err := t.client.NewCancelOrderService().Symbol(instrument.Symbol).OrderID(order.OrderID).Do(ctx); err != nil {
				cancelErrors = append(cancelErrors, fmt.Errorf("order ID %d: %w", order.OrderID, err))
				logger.Infof("  ⚠ 撤销旧版条件单失败：%v", err)
				continue
			}
			canceledCount++
		}
	}
	algoOrders, err := t.client.NewListOpenAlgoOrdersService().Symbol(instrument.Symbol).Do(ctx)
	if err == nil {
		for _, algoOrder := range algoOrders {
			if !matchesBinanceProtection(kind, string(algoOrder.OrderType)) {
				continue
			}
			if _, err := t.client.NewCancelAlgoOrderService().AlgoID(algoOrder.AlgoId).Do(ctx); err != nil {
				cancelErrors = append(cancelErrors, fmt.Errorf("algo ID %d: %w", algoOrder.AlgoId, err))
				logger.Infof("  ⚠ 撤销 Algo 条件单失败：%v", err)
				continue
			}
			canceledCount++
		}
	}
	if canceledCount == 0 && len(cancelErrors) > 0 {
		return fmt.Errorf("failed to cancel Binance protection orders: %v", cancelErrors)
	}
	return nil
}

func matchesBinanceProtection(kind tradingdomain.ProtectionKind, orderType string) bool {
	orderType = strings.ToUpper(orderType)
	isStop := orderType == "STOP_MARKET" || orderType == "STOP"
	isTakeProfit := orderType == "TAKE_PROFIT_MARKET" || orderType == "TAKE_PROFIT"
	switch kind {
	case tradingdomain.ProtectionStopLoss:
		return isStop
	case tradingdomain.ProtectionTakeProfit:
		return isTakeProfit
	default:
		return isStop || isTakeProfit
	}
}

// CancelOrders 按作用域撤销订单。
func (t *FuturesTrader) CancelOrders(ctx context.Context, request tradingdomain.CancelOrderRequest) error {
	switch request.Scope {
	case tradingdomain.CancelSingle:
		orderID, err := strconv.ParseInt(request.OrderID, 10, 64)
		if err != nil {
			return fmt.Errorf("invalid order ID: %w", err)
		}
		if _, err := t.client.NewCancelOrderService().Symbol(request.Instrument.Symbol).OrderID(orderID).Do(ctx); err != nil {
			return fmt.Errorf("failed to cancel order: %w", err)
		}
		return nil
	case tradingdomain.CancelStopLoss:
		return t.cancelConditionalOrders(ctx, request.Instrument, tradingdomain.ProtectionStopLoss)
	case tradingdomain.CancelTakeProfit:
		return t.cancelConditionalOrders(ctx, request.Instrument, tradingdomain.ProtectionTakeProfit)
	case tradingdomain.CancelAllProtection:
		return t.cancelConditionalOrders(ctx, request.Instrument, "")
	case tradingdomain.CancelAll:
		if err := t.client.NewCancelAllOpenOrdersService().Symbol(request.Instrument.Symbol).Do(ctx); err != nil {
			logger.Infof("  ⚠ 撤销旧版订单失败：%v", err)
		}
		if err := t.client.NewCancelAllAlgoOpenOrdersService().Symbol(request.Instrument.Symbol).Do(ctx); err != nil {
			if !contains(err.Error(), "no algo") && !contains(err.Error(), "No algo") {
				logger.Infof("  ⚠ 撤销 Algo 订单失败：%v", err)
			}
		}
		return nil
	default:
		return fmt.Errorf("invalid cancel scope %q", request.Scope)
	}
}

// OrderBook 获取指定交易对象的订单簿。
func (t *FuturesTrader) OrderBook(ctx context.Context, instrument tradingdomain.InstrumentID, depth int) (tradingdomain.OrderBook, error) {
	if depth <= 0 {
		depth = 20
	}
	book, err := t.client.NewDepthService().Symbol(instrument.Symbol).Limit(depth).Do(ctx)
	if err != nil {
		return tradingdomain.OrderBook{}, fmt.Errorf("failed to get order book: %w", err)
	}
	convert := func(levels []futures.Bid) ([]tradingdomain.PriceLevel, error) {
		result := make([]tradingdomain.PriceLevel, 0, len(levels))
		for _, level := range levels {
			priceRaw, err := binanceDecimal(level.Price)
			if err != nil {
				return nil, err
			}
			qtyRaw, err := binanceDecimal(level.Quantity)
			if err != nil {
				return nil, err
			}
			price, err := tradingdomain.NewPrice(priceRaw)
			if err != nil {
				return nil, err
			}
			quantity, err := tradingdomain.NewQuantity(qtyRaw)
			if err != nil {
				return nil, err
			}
			result = append(result, tradingdomain.PriceLevel{Price: price, Quantity: quantity})
		}
		return result, nil
	}
	result := tradingdomain.OrderBook{Instrument: instrument}
	if result.Bids, err = convert(book.Bids); err != nil {
		return result, err
	}
	if result.Asks, err = convert(book.Asks); err != nil {
		return result, err
	}
	return result, nil
}
