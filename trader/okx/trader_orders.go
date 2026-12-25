package okx

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	tradingdomain "nofx/domain/trading"
	"nofx/logger"

	"github.com/shopspring/decimal"
)

type okxOrderRequest struct {
	InstID     string `json:"instId"`
	TdMode     string `json:"tdMode"`
	Side       string `json:"side"`
	OrdType    string `json:"ordType"`
	Sz         string `json:"sz"`
	ClOrdID    string `json:"clOrdId"`
	Tag        string `json:"tag"`
	Px         string `json:"px,omitempty"`
	PosSide    string `json:"posSide,omitempty"`
	ReduceOnly bool   `json:"reduceOnly,omitempty"`
}

type okxProtectionRequest struct {
	InstID      string `json:"instId"`
	TdMode      string `json:"tdMode"`
	Side        string `json:"side"`
	PosSide     string `json:"posSide"`
	OrdType     string `json:"ordType"`
	Sz          string `json:"sz"`
	AlgoClOrdID string `json:"algoClOrdId"`
	Tag         string `json:"tag"`
	SLTriggerPx string `json:"slTriggerPx,omitempty"`
	SLOrdPx     string `json:"slOrdPx,omitempty"`
	TPTriggerPx string `json:"tpTriggerPx,omitempty"`
	TPOrdPx     string `json:"tpOrdPx,omitempty"`
}

type okxCancelOrderRequest struct {
	InstID string `json:"instId"`
	OrdID  string `json:"ordId"`
}

type okxCancelAlgoRequest struct {
	AlgoID string `json:"algoId"`
	InstID string `json:"instId"`
}

func okxOrderSide(value string) tradingdomain.OrderSide {
	if strings.EqualFold(strings.TrimSpace(value), "sell") {
		return tradingdomain.OrderSell
	}
	return tradingdomain.OrderBuy
}

func okxPositionSide(value string) tradingdomain.PositionSide {
	if side, err := tradingdomain.ParsePositionSide(value); err == nil {
		return side
	}
	return tradingdomain.PositionLong
}

func okxOrderType(value string) tradingdomain.OrderType {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "market", "ioc", "fok":
		return tradingdomain.OrderTypeMarket
	case "limit", "post_only":
		return tradingdomain.OrderTypeLimit
	case "stop_market", "stop":
		return tradingdomain.OrderTypeStopMarket
	case "take_profit_market", "take_profit":
		return tradingdomain.OrderTypeTakeProfitMarket
	default:
		return tradingdomain.OrderType(strings.ToUpper(strings.TrimSpace(value)))
	}
}

func okxBaseQuantityDecimal(contracts string, ctVal float64) (decimal.Decimal, error) {
	if ctVal <= 0 || math.IsNaN(ctVal) || math.IsInf(ctVal, 0) {
		return decimal.Zero, fmt.Errorf("invalid OKX contract value %v", ctVal)
	}
	size, err := decimal.NewFromString(strings.TrimSpace(contracts))
	if err != nil || size.IsNegative() {
		return decimal.Zero, fmt.Errorf("invalid OKX contract size %q", contracts)
	}
	return size.Mul(decimal.NewFromFloat(ctVal)), nil
}

// 对提交和累计的合约张数使用相同的十进制转换。
func baseQuantity(contracts string, ctVal float64) (float64, error) {
	quantity, err := okxBaseQuantityDecimal(contracts, ctVal)
	if err != nil {
		return 0, err
	}
	return quantity.InexactFloat64(), nil
}

// SubmitOrder 提交市价或限价订单。
func (t *OKXTrader) SubmitOrder(ctx context.Context, intent tradingdomain.OrderIntent) (tradingdomain.OrderReport, error) {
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
		return base, fmt.Errorf("OKX typed venue does not support order type %s", intent.Type)
	}
	if !intent.Side.Valid() {
		return base, fmt.Errorf("invalid order side %q", intent.Side)
	}
	if intent.Effect == tradingdomain.EffectProtect {
		return base, fmt.Errorf("protective orders must use SubmitProtection")
	}
	symbol := intent.Instrument.Symbol
	instID := t.convertSymbol(symbol)
	if intent.Type == tradingdomain.OrderTypeMarket && intent.Effect == tradingdomain.EffectOpen {
		if err := t.CancelOrders(ctx, tradingdomain.CancelOrderRequest{
			Scope: tradingdomain.CancelAll, Instrument: intent.Instrument,
		}); err != nil {
			logger.Infof("  ⚠ 撤销旧挂单失败（可能原本就没有挂单）：%v", err)
		}
		if intent.Leverage > 0 {
			if err := t.SetLeverage(ctx, intent.Instrument, intent.Leverage); err != nil {
				logger.Infof("  ⚠️ 设置杠杆失败：%v", err)
			}
		}
	}
	inst, err := t.getInstrumentContext(ctx, symbol)
	if err != nil {
		return base, fmt.Errorf("failed to get instrument info: %w", err)
	}
	ctVal, err := okxCtValDecimal(inst)
	if err != nil {
		return base, err
	}

	quantity := intent.Quantity
	marginMode := tradingdomain.MarginMode(t.marginMode())
	if intent.Type == tradingdomain.OrderTypeMarket && intent.Effect == tradingdomain.EffectClose {
		t.InvalidatePositionCache()
		positions, err := t.Positions(ctx)
		if err != nil {
			return base, fmt.Errorf("failed to get positions: %w", err)
		}
		found := false
		for _, pos := range positions {
			if t.convertSymbol(pos.Instrument.Symbol) != instID || pos.Side != intent.PositionSide {
				continue
			}
			actual := pos.Quantity
			if quantity.IsZero() || quantity.Decimal().GreaterThan(actual.Decimal()) {
				quantity = actual
			}
			marginMode = t.positionMarginMode(pos.Instrument, pos.Side)
			found = true
			break
		}
		if !found || quantity.IsZero() {
			return base, fmt.Errorf("no %s position found for %s on OKX", intent.PositionSide, symbol)
		}
	}
	if quantity.IsZero() {
		return base, fmt.Errorf("order quantity must be greater than zero")
	}
	if intent.Type == tradingdomain.OrderTypeLimit && !intent.Price.IsPositive() {
		return base, fmt.Errorf("limit order requires positive price")
	}
	contracts := quantity.Decimal().Div(ctVal)
	if intent.Type == tradingdomain.OrderTypeMarket && inst.MaxMktSz > 0 {
		maxContracts := decimal.NewFromFloat(inst.MaxMktSz)
		if contracts.GreaterThan(maxContracts) {
			logger.Infof("  ⚠️ OKX 市价单数量 %s 超过上限 %s，降至上限", contracts, maxContracts)
			contracts = maxContracts
		}
	}
	if !(inst.LotSz > 0) || math.IsNaN(inst.LotSz) || math.IsInf(inst.LotSz, 0) {
		return base, fmt.Errorf("invalid OKX lot size %v", inst.LotSz)
	}
	precision, err := tradingdomain.NewPrecisionFromStep(decimal.NewFromFloat(inst.LotSz))
	if err != nil {
		return base, err
	}
	alignedContracts := precision.Align(contracts, tradingdomain.RoundDown)
	if !alignedContracts.IsPositive() {
		return base, fmt.Errorf("quantity %s is below one %s contract", quantity, symbol)
	}
	szStr := precision.Format(alignedContracts)
	submittedQuantity, err := okxBaseQuantityDecimal(szStr, inst.CtVal)
	if err != nil {
		return base, err
	}
	submitted, err := tradingdomain.NewQuantity(submittedQuantity)
	if err != nil {
		return base, err
	}
	base.RequestedQuantity = submitted

	orderType := "market"
	body := okxOrderRequest{
		InstID: instID, TdMode: string(marginMode), Side: strings.ToLower(intent.Side.String()),
		OrdType: orderType, Sz: szStr, ClOrdID: okxClientOrderID(intent.ClientOrderID), Tag: okxTag,
	}
	if intent.Type == tradingdomain.OrderTypeLimit {
		orderType = "limit"
		body.OrdType = orderType
		body.Px = intent.Price.Decimal().StringFixed(8)
		if intent.PostOnly {
			body.OrdType = "post_only"
		}
	}
	if t.positionMode == "long_short_mode" {
		body.PosSide = intent.PositionSide.String()
	}
	if intent.ReduceOnly {
		body.ReduceOnly = true
	}
	logger.Infof("  📊 OKX 提交%s单：%s %s sz=%s", orderType, instID, strings.ToLower(intent.Side.String()), szStr)

	data, err := t.doRequestContext(ctx, "POST", okxOrderPath, body)
	if err != nil {
		return base, fmt.Errorf("failed to submit OKX order: %w", err)
	}
	var orders []struct {
		OrdID   string `json:"ordId"`
		ClOrdID string `json:"clOrdId"`
		SCode   string `json:"sCode"`
		SMsg    string `json:"sMsg"`
	}
	if err := json.Unmarshal(data, &orders); err != nil {
		return base, fmt.Errorf("failed to parse order response: %w", err)
	}
	if len(orders) == 0 {
		return base, fmt.Errorf("empty OKX order response")
	}
	if orders[0].SCode != "0" {
		return base, fmt.Errorf("OKX order failed: %s", orders[0].SMsg)
	}
	report := base
	report.VenueOrderID = strings.TrimSpace(orders[0].OrdID)
	if report.VenueOrderID == "" {
		return base, fmt.Errorf("OKX order for %s missing order ID", symbol)
	}
	if key, err := tradingdomain.NewIdempotencyKey(orders[0].ClOrdID); err == nil {
		report.ClientOrderID = key
	}
	if intent.Type == tradingdomain.OrderTypeMarket && intent.Effect == tradingdomain.EffectOpen {
		return t.openAcknowledgement(ctx, report, submitted)
	}
	if intent.Type == tradingdomain.OrderTypeMarket && intent.Effect == tradingdomain.EffectClose {
		t.InvalidatePositionCache()
	}
	report.State = tradingdomain.OrderOpen
	report.ObservedAt = time.Now().UTC()
	return report, nil
}

// openAcknowledgement 表示市价开仓已被受理。若立即查询到已终态的完整成交，
// 则把该回执提升为终态；否则保持待确认并依赖对账。
func (t *OKXTrader) openAcknowledgement(ctx context.Context, base tradingdomain.OrderReport, submitted tradingdomain.Quantity) (tradingdomain.OrderReport, error) {
	if strings.TrimSpace(base.VenueOrderID) == "" {
		return base, fmt.Errorf("OKX open for %s missing order ID", base.Instrument.Symbol)
	}
	base.State = tradingdomain.OrderOpen
	base.RequestedQuantity = submitted
	status, err := t.Order(ctx, base.Instrument, base.VenueOrderID)
	if err != nil {
		return base, nil
	}
	if status.State.IsTerminal() && status.HasFill() && status.FilledQuantity.Decimal().LessThanOrEqual(submitted.Decimal()) {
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
func (t *OKXTrader) Order(ctx context.Context, instrument tradingdomain.InstrumentID, orderID string) (tradingdomain.OrderReport, error) {
	instID := t.convertSymbol(instrument.Symbol)
	path := fmt.Sprintf("/api/v5/trade/order?instId=%s&ordId=%s", instID, orderID)
	data, err := t.doRequestContext(ctx, "GET", path, nil)
	if err != nil {
		return tradingdomain.OrderReport{}, fmt.Errorf("failed to get order status: %w", err)
	}
	var orders []struct {
		OrdID     string `json:"ordId"`
		ClOrdID   string `json:"clOrdId"`
		State     string `json:"state"`
		AvgPx     string `json:"avgPx"`
		Px        string `json:"px"`
		Sz        string `json:"sz"`
		AccFillSz string `json:"accFillSz"`
		Fee       string `json:"fee"`
		Side      string `json:"side"`
		OrdType   string `json:"ordType"`
	}
	if err := json.Unmarshal(data, &orders); err != nil {
		return tradingdomain.OrderReport{}, fmt.Errorf("failed to parse order status: %w", err)
	}
	if len(orders) == 0 {
		return tradingdomain.OrderReport{}, fmt.Errorf("order not found")
	}
	order := orders[0]
	report := tradingdomain.OrderReport{
		VenueOrderID: orderID,
		Instrument:   instrument,
		Side:         okxOrderSide(order.Side),
		State:        tradingdomain.ParseOrderState(order.State),
		Commission:   tradingdomain.ZeroMoney("USDT"),
		ObservedAt:   time.Now().UTC(),
	}
	if order.OrdID != "" {
		report.VenueOrderID = order.OrdID
	}
	if key, err := tradingdomain.NewIdempotencyKey(order.ClOrdID); err == nil {
		report.ClientOrderID = key
	}
	if order.State != "" && report.State == tradingdomain.OrderUnknown {
		report.Reason = order.State
	}
	if avgPrice, err := okxDecimal(order.AvgPx); err != nil {
		return report, err
	} else if avgPrice.IsPositive() {
		report.AverageFillPrice, _ = tradingdomain.NewPrice(avgPrice)
	}
	if limitPrice, err := okxDecimal(order.Px); err != nil {
		return report, err
	} else if limitPrice.IsPositive() {
		report.LimitPrice, _ = tradingdomain.NewPrice(limitPrice)
	}
	if fee, err := okxDecimal(order.Fee); err != nil {
		return report, err
	} else if !fee.IsZero() {
		report.Commission = tradingdomain.NewMoney(fee.Neg(), "USDT")
	}
	if order.AccFillSz != "" || order.Sz != "" {
		inst, err := t.getInstrumentContext(ctx, instrument.Symbol)
		if err != nil {
			return report, fmt.Errorf("get contract value for %s: %w", instrument.Symbol, err)
		}
		if order.AccFillSz != "" && order.AccFillSz != "0" {
			filled, err := okxBaseQuantityDecimal(order.AccFillSz, inst.CtVal)
			if err != nil {
				return report, err
			}
			report.FilledQuantity, _ = tradingdomain.NewQuantity(filled)
		}
		if order.Sz != "" {
			requested, err := okxBaseQuantityDecimal(order.Sz, inst.CtVal)
			if err != nil {
				return report, err
			}
			report.RequestedQuantity, _ = tradingdomain.NewQuantity(requested)
		}
	}
	return report, nil
}

// OrderByClientIndex 在 OKX 上不支持按客户端序号查询。
func (t *OKXTrader) OrderByClientIndex(context.Context, tradingdomain.InstrumentID, int64) (tradingdomain.OrderReport, error) {
	return tradingdomain.OrderReport{}, fmt.Errorf("client order index lookup is not supported by OKX")
}

// OpenOrders 获取指定交易对象的所有挂单和条件单。
func (t *OKXTrader) OpenOrders(ctx context.Context, instrument tradingdomain.InstrumentID) ([]tradingdomain.RestingOrder, error) {
	symbol := instrument.Symbol
	instID := t.convertSymbol(symbol)
	inst, err := t.getInstrumentContext(ctx, symbol)
	if err != nil {
		return nil, fmt.Errorf("failed to get instrument info: %w", err)
	}
	if _, err := okxCtValDecimal(inst); err != nil {
		return nil, err
	}
	result := make([]tradingdomain.RestingOrder, 0)
	path := fmt.Sprintf("%s?instId=%s&instType=SWAP", okxPendingOrdersPath, instID)
	data, err := t.doRequestContext(ctx, "GET", path, nil)
	if err != nil {
		logger.Warnf("[OKX] 获取挂单失败：%v", err)
	} else if len(data) > 0 {
		var orders []struct {
			OrdID   string `json:"ordId"`
			ClOrdID string `json:"clOrdId"`
			InstID  string `json:"instId"`
			Side    string `json:"side"`
			PosSide string `json:"posSide"`
			OrdType string `json:"ordType"`
			Px      string `json:"px"`
			Sz      string `json:"sz"`
			State   string `json:"state"`
		}
		if err := json.Unmarshal(data, &orders); err != nil {
			return nil, fmt.Errorf("failed to parse OKX open orders: %w", err)
		}
		for _, order := range orders {
			price, err := okxDecimal(order.Px)
			if err != nil {
				return nil, err
			}
			size, err := okxBaseQuantityDecimal(order.Sz, inst.CtVal)
			if err != nil {
				return nil, err
			}
			priceValue, _ := tradingdomain.NewPrice(price)
			quantity, _ := tradingdomain.NewQuantity(size)
			resting := tradingdomain.RestingOrder{
				OrderID:      order.OrdID,
				Instrument:   instrument,
				Side:         okxOrderSide(order.Side),
				PositionSide: okxPositionSide(order.PosSide),
				Type:         okxOrderType(order.OrdType),
				Price:        priceValue,
				Quantity:     quantity,
				State:        tradingdomain.ParseOrderState(order.State),
			}
			if resting.State == tradingdomain.OrderUnknown {
				resting.State = tradingdomain.OrderOpen
			}
			if key, err := tradingdomain.NewIdempotencyKey(order.ClOrdID); err == nil {
				resting.ClientOrderID = key
			}
			result = append(result, resting)
		}
	}

	algoPath := fmt.Sprintf("%s?instId=%s&instType=SWAP&ordType=conditional", okxAlgoPendingPath, instID)
	algoData, err := t.doRequestContext(ctx, "GET", algoPath, nil)
	if err != nil {
		logger.Warnf("[OKX] 获取算法订单失败：%v", err)
	} else if len(algoData) > 0 {
		var algoOrders []struct {
			AlgoID      string `json:"algoId"`
			InstID      string `json:"instId"`
			Side        string `json:"side"`
			PosSide     string `json:"posSide"`
			OrdType     string `json:"ordType"`
			TriggerPx   string `json:"triggerPx"`
			SlTriggerPx string `json:"slTriggerPx"`
			TpTriggerPx string `json:"tpTriggerPx"`
			Sz          string `json:"sz"`
			State       string `json:"state"`
		}
		if err := json.Unmarshal(algoData, &algoOrders); err != nil {
			return nil, fmt.Errorf("failed to parse OKX algo orders: %w", err)
		}
		for _, order := range algoOrders {
			quantityValue, err := okxBaseQuantityDecimal(order.Sz, inst.CtVal)
			if err != nil {
				return nil, err
			}
			quantity, _ := tradingdomain.NewQuantity(quantityValue)
			base := tradingdomain.RestingOrder{
				Instrument:   instrument,
				Side:         okxOrderSide(order.Side),
				PositionSide: okxPositionSide(order.PosSide),
				Quantity:     quantity,
				State:        tradingdomain.OrderOpen,
			}
			if order.State != "" {
				if state := tradingdomain.ParseOrderState(order.State); state != tradingdomain.OrderUnknown {
					base.State = state
				}
			}
			if order.SlTriggerPx != "" {
				trigger, err := okxDecimal(order.SlTriggerPx)
				if err != nil {
					return nil, err
				}
				if trigger.IsPositive() {
					item := base
					item.OrderID = order.AlgoID + "_sl"
					item.Type = tradingdomain.OrderTypeStopMarket
					item.TriggerPrice, _ = tradingdomain.NewPrice(trigger)
					result = append(result, item)
				}
			}
			if order.TpTriggerPx != "" {
				trigger, err := okxDecimal(order.TpTriggerPx)
				if err != nil {
					return nil, err
				}
				if trigger.IsPositive() {
					item := base
					item.OrderID = order.AlgoID + "_tp"
					item.Type = tradingdomain.OrderTypeTakeProfitMarket
					item.TriggerPrice, _ = tradingdomain.NewPrice(trigger)
					result = append(result, item)
				}
			}
			if order.TriggerPx != "" && order.SlTriggerPx == "" && order.TpTriggerPx == "" {
				trigger, err := okxDecimal(order.TriggerPx)
				if err != nil {
					return nil, err
				}
				if trigger.IsPositive() {
					item := base
					item.OrderID = order.AlgoID
					item.Type = tradingdomain.OrderTypeStopMarket
					item.TriggerPrice, _ = tradingdomain.NewPrice(trigger)
					result = append(result, item)
				}
			}
		}
	}
	return result, nil
}

// SubmitProtection 提交止损或止盈条件单。
func (t *OKXTrader) SubmitProtection(ctx context.Context, intent tradingdomain.ProtectionIntent) (tradingdomain.OrderReport, error) {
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
	inst, err := t.getInstrumentContext(ctx, intent.Instrument.Symbol)
	if err != nil {
		return base, fmt.Errorf("failed to get instrument info: %w", err)
	}
	ctVal, err := okxCtValDecimal(inst)
	if err != nil {
		return base, err
	}
	if !(inst.LotSz > 0) || math.IsNaN(inst.LotSz) || math.IsInf(inst.LotSz, 0) {
		return base, fmt.Errorf("invalid OKX lot size %v", inst.LotSz)
	}
	precision, err := tradingdomain.NewPrecisionFromStep(decimal.NewFromFloat(inst.LotSz))
	if err != nil {
		return base, err
	}
	contracts := precision.Align(intent.Quantity.Decimal().Div(ctVal), tradingdomain.RoundDown)
	if !contracts.IsPositive() {
		return base, fmt.Errorf("protection quantity is below one %s contract", intent.Instrument.Symbol)
	}
	szStr := precision.Format(contracts)
	side := tradingdomain.OrderSell
	if intent.PositionSide == tradingdomain.PositionShort {
		side = tradingdomain.OrderBuy
	}
	body := okxProtectionRequest{
		InstID: t.convertSymbol(intent.Instrument.Symbol), TdMode: t.marginMode(),
		Side: strings.ToLower(side.String()), PosSide: intent.PositionSide.String(),
		OrdType: "conditional", Sz: szStr, AlgoClOrdID: okxClientOrderID(intent.ClientOrderID), Tag: okxTag,
	}
	if intent.Kind == tradingdomain.ProtectionStopLoss {
		body.SLTriggerPx = intent.TriggerPrice.Decimal().StringFixed(8)
		body.SLOrdPx = "-1"
	} else {
		body.TPTriggerPx = intent.TriggerPrice.Decimal().StringFixed(8)
		body.TPOrdPx = "-1"
	}
	data, err := t.doRequestContext(ctx, "POST", okxAlgoOrderPath, body)
	if err != nil {
		return base, fmt.Errorf("failed to submit OKX protection: %w", err)
	}
	if len(strings.TrimSpace(string(data))) > 0 && string(data) != "null" {
		var responses []struct {
			AlgoID string `json:"algoId"`
			SCode  string `json:"sCode"`
			SMsg   string `json:"sMsg"`
		}
		if err := json.Unmarshal(data, &responses); err != nil {
			return base, fmt.Errorf("failed to parse OKX protection response: %w", err)
		}
		if len(responses) > 0 {
			if responses[0].SCode != "" && responses[0].SCode != "0" {
				return base, fmt.Errorf("OKX protection rejected: %s", responses[0].SMsg)
			}
			base.VenueOrderID = responses[0].AlgoID
		}
	}
	submitted, _ := okxBaseQuantityDecimal(szStr, inst.CtVal)
	base.RequestedQuantity, _ = tradingdomain.NewQuantity(submitted)
	base.Side = side
	base.State = tradingdomain.OrderSubmitted
	base.ObservedAt = time.Now().UTC()
	logger.Infof("  ✓ OKX %s 已设置：%s @ %s", intent.Kind, intent.Instrument.Symbol, intent.TriggerPrice)
	return base, nil
}

func (t *OKXTrader) cancelAlgoOrders(ctx context.Context, instrument tradingdomain.InstrumentID, scope tradingdomain.CancelScope) error {
	instID := t.convertSymbol(instrument.Symbol)
	path := fmt.Sprintf("%s?instType=SWAP&instId=%s&ordType=conditional", okxAlgoPendingPath, instID)
	data, err := t.doRequestContext(ctx, "GET", path, nil)
	if err != nil {
		return fmt.Errorf("failed to get pending algo orders for %s: %w", instrument.Symbol, err)
	}
	var orders []struct {
		AlgoID      string `json:"algoId"`
		InstID      string `json:"instId"`
		SlTriggerPx string `json:"slTriggerPx"`
		TpTriggerPx string `json:"tpTriggerPx"`
		TriggerPx   string `json:"triggerPx"`
	}
	if err := json.Unmarshal(data, &orders); err != nil {
		return fmt.Errorf("failed to parse pending algo orders for %s: %w", instrument.Symbol, err)
	}
	canceled := 0
	for _, order := range orders {
		if scope == tradingdomain.CancelStopLoss && order.SlTriggerPx == "" && order.TriggerPx == "" {
			continue
		}
		if scope == tradingdomain.CancelTakeProfit && order.TpTriggerPx == "" {
			continue
		}
		body := []okxCancelAlgoRequest{{AlgoID: order.AlgoID, InstID: order.InstID}}
		if _, err := t.doRequestContext(ctx, "POST", okxCancelAlgoPath, body); err != nil {
			logger.Infof("  ⚠️ 撤销算法订单失败：%v", err)
			continue
		}
		canceled++
	}
	if canceled > 0 {
		logger.Infof("  ✓ 已撤销 %d 个 %s 的算法订单", canceled, instrument.Symbol)
	}
	return nil
}

// CancelOrders 按作用域撤销订单。
func (t *OKXTrader) CancelOrders(ctx context.Context, request tradingdomain.CancelOrderRequest) error {
	instID := t.convertSymbol(request.Instrument.Symbol)
	switch request.Scope {
	case tradingdomain.CancelSingle:
		if strings.TrimSpace(request.OrderID) == "" {
			return fmt.Errorf("single order cancellation requires an order ID")
		}
		body := okxCancelOrderRequest{InstID: instID, OrdID: request.OrderID}
		if _, err := t.doRequestContext(ctx, "POST", okxCancelOrderPath, body); err != nil {
			return fmt.Errorf("failed to cancel OKX order %s: %w", request.OrderID, err)
		}
		return nil
	case tradingdomain.CancelStopLoss, tradingdomain.CancelTakeProfit, tradingdomain.CancelAllProtection:
		return t.cancelAlgoOrders(ctx, request.Instrument, request.Scope)
	case tradingdomain.CancelAll:
		path := fmt.Sprintf("%s?instType=SWAP&instId=%s", okxPendingOrdersPath, instID)
		data, err := t.doRequestContext(ctx, "GET", path, nil)
		if err != nil {
			return fmt.Errorf("failed to get pending orders for %s: %w", request.Instrument.Symbol, err)
		}
		var orders []struct {
			OrdID  string `json:"ordId"`
			InstID string `json:"instId"`
		}
		if err := json.Unmarshal(data, &orders); err != nil {
			return fmt.Errorf("failed to parse pending orders for %s: %w", request.Instrument.Symbol, err)
		}
		for _, order := range orders {
			body := okxCancelOrderRequest{InstID: order.InstID, OrdID: order.OrdID}
			if _, err := t.doRequestContext(ctx, "POST", okxCancelOrderPath, body); err != nil {
				logger.Infof("  ⚠ 撤销订单 %s（%s）失败：%v", order.OrdID, request.Instrument.Symbol, err)
			}
		}
		if err := t.cancelAlgoOrders(ctx, request.Instrument, tradingdomain.CancelAllProtection); err != nil {
			logger.Infof("  ⚠ 撤销 %s 的算法订单失败：%v", request.Instrument.Symbol, err)
		}
		return nil
	default:
		return fmt.Errorf("invalid cancel scope %q", request.Scope)
	}
}

// OrderBook 获取指定交易对象的订单簿。
func (t *OKXTrader) OrderBook(ctx context.Context, instrument tradingdomain.InstrumentID, depth int) (tradingdomain.OrderBook, error) {
	instID := t.convertSymbol(instrument.Symbol)
	path := fmt.Sprintf("/api/v5/market/books?instId=%s&sz=%d", instID, depth)
	data, err := t.doRequestContext(ctx, "GET", path, nil)
	if err != nil {
		return tradingdomain.OrderBook{}, fmt.Errorf("failed to get order book: %w", err)
	}
	var result []struct {
		Bids [][]string `json:"bids"`
		Asks [][]string `json:"asks"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return tradingdomain.OrderBook{}, fmt.Errorf("failed to parse order book: %w", err)
	}
	book := tradingdomain.OrderBook{Instrument: instrument}
	if len(result) == 0 {
		return book, nil
	}
	convert := func(rows [][]string) ([]tradingdomain.PriceLevel, error) {
		levels := make([]tradingdomain.PriceLevel, 0, len(rows))
		for _, row := range rows {
			if len(row) < 2 {
				continue
			}
			priceRaw, err := okxDecimal(row[0])
			if err != nil {
				return nil, err
			}
			quantityRaw, err := okxDecimal(row[1])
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
	if book.Bids, err = convert(result[0].Bids); err != nil {
		return tradingdomain.OrderBook{}, err
	}
	if book.Asks, err = convert(result[0].Asks); err != nil {
		return tradingdomain.OrderBook{}, err
	}
	return book, nil
}
