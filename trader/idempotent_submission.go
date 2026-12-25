package trader

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	tradingdomain "nofx/domain/trading"
	"nofx/store"

	"github.com/shopspring/decimal"
)

// ErrIdempotentOrderPending 表示相同幂等键的订单已经提交或结果尚未确认，
// 后端不得在没有交易所回执的情况下再次下单。
var ErrIdempotentOrderPending = errors.New("idempotent order already pending")

// submitOrder 是自动交易员提交订单的唯一入口。存在仓储时，先持久化
// PENDING_SUBMISSION 意图，再调用类型化交易所端口，并把规范化回执写回同一记录。
// 重启后命中相同幂等键时只查询或阻断，不会重复发送订单。
func (at *AutoTrader) submitOrder(ctx context.Context, intent tradingdomain.OrderIntent) (tradingdomain.OrderReport, error) {
	caps, capsErr := at.executionVenue().OrderCapabilities(ctx, intent.Instrument)
	if capsErr != nil {
		return tradingdomain.OrderReport{}, capsErr
	}
	if err := caps.Validate(intent); err != nil {
		return tradingdomain.OrderReport{}, err
	}
	if at.store == nil {
		return at.executionVenue().SubmitOrder(ctx, intent)
	}
	orders := at.store.Order()
	existing, err := orders.GetOrderByClientOrderID(at.id, intent.ClientOrderID.String())
	if err != nil {
		return tradingdomain.OrderReport{}, err
	}
	if existing != nil {
		report := at.orderReportFromRecord(existing, intent)
		if !report.IsTerminal() && (report.VenueOrderID != "" || report.ClientOrderIndex > 0) {
			var current tradingdomain.OrderReport
			var queryErr error
			reference := tradingdomain.OrderReferenceFromReport(report)
			if reference.Validate() == nil {
				current, queryErr = at.executionVenue().ResolveOrder(ctx, intent.Instrument, reference)
			}
			if queryErr == nil {
				if merged, mergeErr := tradingdomain.ApplyOrderReport(report, current); mergeErr == nil {
					report = merged
					_ = orders.UpdateOrderReceipt(at.id, report.ClientOrderID.String(), persistedVenueReference(report), report.State.String(), report.FilledQuantity.Decimal().InexactFloat64(), report.AverageFillPrice.Decimal().InexactFloat64(), report.Commission.InexactFloat64())
				}
			}
		}
		if report.IsTerminal() {
			return report, nil
		}
		return report, fmt.Errorf("%w: %s", ErrIdempotentOrderPending, intent.ClientOrderID)
	}

	pending := at.pendingOrderRecord(intent)
	if err := orders.CreateOrder(pending); err != nil {
		// 并发请求可能同时通过前置查询；数据库唯一索引会拒绝后到者。
		if raced, loadErr := orders.GetOrderByClientOrderID(at.id, intent.ClientOrderID.String()); loadErr == nil && raced != nil {
			return at.orderReportFromRecord(raced, intent), fmt.Errorf("%w: %s", ErrIdempotentOrderPending, intent.ClientOrderID)
		}
		return tradingdomain.OrderReport{}, fmt.Errorf("persist order intent: %w", err)
	}

	report, submitErr := at.executionVenue().SubmitOrder(ctx, intent)
	if report.ClientOrderID == "" {
		report.ClientOrderID = intent.ClientOrderID
	}
	if report.Instrument.Venue == "" {
		report.Instrument = intent.Instrument
	}
	if report.RequestedQuantity.IsZero() {
		report.RequestedQuantity = intent.Quantity
	}
	if report.State == "" {
		report.State = tradingdomain.OrderUnknown
	}
	if updateErr := orders.UpdateOrderReceipt(at.id, intent.ClientOrderID.String(), persistedVenueReference(report), report.State.String(), report.FilledQuantity.Decimal().InexactFloat64(), report.AverageFillPrice.Decimal().InexactFloat64(), report.Commission.InexactFloat64()); updateErr != nil {
		return report, errors.Join(submitErr, fmt.Errorf("persist order receipt: %w", updateErr))
	}
	return report, submitErr
}

func persistedVenueReference(report tradingdomain.OrderReport) string {
	if report.VenueOrderID != "" {
		return report.VenueOrderID
	}
	if report.ClientOrderIndex > 0 {
		return fmt.Sprintf("index:%d", report.ClientOrderIndex)
	}
	return ""
}

func (at *AutoTrader) pendingOrderRecord(intent tradingdomain.OrderIntent) *store.TraderOrder {
	now := time.Now().UTC().UnixMilli()
	action := intent.Effect.String() + "_" + intent.PositionSide.String()
	return &store.TraderOrder{
		TraderID: at.id, ExchangeID: at.exchangeID, ExchangeType: at.exchange,
		ExchangeOrderID: "local:" + intent.ClientOrderID.String(), ClientOrderID: intent.ClientOrderID.String(),
		Symbol: intent.Instrument.Symbol, Side: intent.Side.String(), PositionSide: strings.ToUpper(intent.PositionSide.String()),
		Type: intent.Type.String(), TimeInForce: intent.TimeInForce.String(), Quantity: intent.Quantity.Decimal().InexactFloat64(),
		Price: intent.Price.Decimal().InexactFloat64(), StopPrice: intent.TriggerPrice.Decimal().InexactFloat64(),
		Status: tradingdomain.OrderPendingSubmission.String(), Leverage: intent.Leverage, ReduceOnly: intent.ReduceOnly,
		ClosePosition: intent.CloseAll, OrderAction: action, CreatedAt: now, UpdatedAt: now,
	}
}

func (at *AutoTrader) orderReportFromRecord(order *store.TraderOrder, intent tradingdomain.OrderIntent) tradingdomain.OrderReport {
	instrument, _ := tradingdomain.NewInstrumentID(at.executionVenueName(), order.Symbol)
	key, _ := tradingdomain.NewIdempotencyKey(order.ClientOrderID)
	requested, _ := tradingdomain.NewQuantity(decimal.NewFromFloat(order.Quantity))
	filled, _ := tradingdomain.NewQuantity(decimal.NewFromFloat(order.FilledQuantity))
	average, _ := tradingdomain.NewPrice(decimal.NewFromFloat(order.AvgFillPrice))
	limitPrice, _ := tradingdomain.NewPrice(decimal.NewFromFloat(order.Price))
	reason := ""
	venueID := order.ExchangeOrderID
	if strings.HasPrefix(venueID, "local:") {
		venueID = ""
		reason = tradingdomain.OrderPendingSubmission.String()
	}
	clientIndex := int64(0)
	if after, ok := strings.CutPrefix(venueID, "index:"); ok {
		clientIndex, _ = strconv.ParseInt(after, 10, 64)
		venueID = ""
	}
	state := tradingdomain.ParseOrderState(order.Status)
	return tradingdomain.OrderReport{
		VenueOrderID: venueID, ClientOrderID: key, ClientOrderIndex: clientIndex, Instrument: instrument,
		Effect: intent.Effect, PositionSide: intent.PositionSide, Side: intent.Side,
		State: state, RequestedQuantity: requested, FilledQuantity: filled,
		AverageFillPrice: average, LimitPrice: limitPrice,
		Commission: tradingdomain.NewMoney(decimal.NewFromFloat(order.Commission), tradingdomain.ParseCurrency(order.CommissionAsset)),
		Reason:     reason, ObservedAt: time.UnixMilli(order.UpdatedAt).UTC(),
	}
}
