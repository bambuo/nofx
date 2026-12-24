package trading

import "fmt"

// OrderStateMachine 描述订单生命周期的合法迁移。UNKNOWN 表示尚未获得可靠回执；
// 它是初始歧义态，可从任何未知结果进入已知态。终态只能保持，不能回退到进行中状态。
type OrderStateMachine struct{}

var allowedOrderTransitions = map[OrderState]map[OrderState]bool{
	OrderUnknown: {
		OrderUnknown: true, OrderPendingSubmission: true, OrderPendingConfirmation: true, OrderSubmitted: true,
		OrderOpen: true, OrderPartiallyFilled: true, OrderFilled: true,
		OrderCanceled: true, OrderRejected: true, OrderExpired: true,
	},
	OrderPendingSubmission: {
		OrderPendingSubmission: true, OrderUnknown: true, OrderPendingConfirmation: true, OrderSubmitted: true,
		OrderOpen: true, OrderPartiallyFilled: true, OrderFilled: true,
		OrderCanceled: true, OrderRejected: true, OrderExpired: true,
	},
	OrderPendingConfirmation: {
		OrderPendingConfirmation: true, OrderSubmitted: true, OrderOpen: true,
		OrderPartiallyFilled: true, OrderFilled: true, OrderCanceled: true,
		OrderRejected: true, OrderExpired: true,
	},
	OrderSubmitted: {
		OrderSubmitted: true, OrderOpen: true, OrderPartiallyFilled: true,
		OrderFilled: true, OrderCanceled: true, OrderRejected: true, OrderExpired: true,
	},
	OrderOpen: {
		OrderOpen: true, OrderPartiallyFilled: true, OrderFilled: true,
		OrderCanceled: true, OrderRejected: true, OrderExpired: true,
	},
	OrderPartiallyFilled: {
		OrderPartiallyFilled: true, OrderFilled: true, OrderCanceled: true,
		OrderRejected: true, OrderExpired: true,
	},
	OrderFilled:   {OrderFilled: true},
	OrderCanceled: {OrderCanceled: true},
	OrderRejected: {OrderRejected: true},
	OrderExpired:  {OrderExpired: true},
}

// TransitionOrder 校验并返回下一状态，拒绝终态回退以及同义未知态覆盖已知状态。
func TransitionOrder(current, next OrderState) (OrderState, error) {
	if current == "" {
		current = OrderUnknown
	}
	if next == "" {
		next = OrderUnknown
	}
	allowed, ok := allowedOrderTransitions[current]
	if !ok {
		return current, fmt.Errorf("unknown current order state %q", current)
	}
	if !allowed[next] {
		return current, fmt.Errorf("invalid order state transition %s -> %s", current, next)
	}
	return next, nil
}

// ApplyOrderReport 将新的累计回执归约到已有订单快照。调用方据此保证成交数量单调递增、
// 对象身份不被混淆，并保留先前已经观测到的交易所订单号与累计成交量。
func ApplyOrderReport(current, next OrderReport) (OrderReport, error) {
	if current.Instrument.Venue != "" && next.Instrument.Venue != "" && current.Instrument.Key() != next.Instrument.Key() {
		return current, fmt.Errorf("order report instrument changed from %s to %s", current.Instrument.Key(), next.Instrument.Key())
	}
	if current.ClientOrderID != "" && next.ClientOrderID != "" && current.ClientOrderID != next.ClientOrderID {
		return current, fmt.Errorf("order report client order ID changed from %s to %s", current.ClientOrderID, next.ClientOrderID)
	}
	if current.VenueOrderID != "" && next.VenueOrderID != "" && current.VenueOrderID != next.VenueOrderID {
		return current, fmt.Errorf("order report venue order ID changed from %s to %s", current.VenueOrderID, next.VenueOrderID)
	}
	if next.FilledQuantity.Decimal().LessThan(current.FilledQuantity.Decimal()) {
		return current, fmt.Errorf("order %s filled quantity regressed from %s to %s", orderIdentity(current), current.FilledQuantity, next.FilledQuantity)
	}
	previousState := current.State
	if previousState == "" {
		previousState = OrderUnknown
	}
	nextState := next.State
	if nextState == "" {
		nextState = OrderUnknown
	}
	state, err := TransitionOrder(previousState, nextState)
	if err != nil {
		return current, fmt.Errorf("order %s: %w", orderIdentity(current), err)
	}
	merged := next
	merged.State = state
	if merged.VenueOrderID == "" {
		merged.VenueOrderID = current.VenueOrderID
	}
	if merged.ClientOrderID == "" {
		merged.ClientOrderID = current.ClientOrderID
	}
	if merged.ClientOrderIndex == 0 {
		merged.ClientOrderIndex = current.ClientOrderIndex
	}
	if merged.Instrument.Venue == "" {
		merged.Instrument = current.Instrument
	}
	if merged.Effect == "" {
		merged.Effect = current.Effect
	}
	if merged.PositionSide == "" {
		merged.PositionSide = current.PositionSide
	}
	if merged.Side == "" {
		merged.Side = current.Side
	}
	if merged.RequestedQuantity.IsZero() {
		merged.RequestedQuantity = current.RequestedQuantity
	}
	if merged.FilledQuantity.IsZero() && current.FilledQuantity.Decimal().IsPositive() {
		merged.FilledQuantity = current.FilledQuantity
	}
	if !merged.AverageFillPrice.IsPositive() && current.AverageFillPrice.IsPositive() {
		merged.AverageFillPrice = current.AverageFillPrice
	}
	if merged.Commission.Amount().IsZero() && current.Commission.Amount().IsPositive() {
		merged.Commission = current.Commission
	}
	if merged.ObservedAt.IsZero() {
		merged.ObservedAt = current.ObservedAt
	}
	return merged, nil
}

func orderIdentity(report OrderReport) string {
	if report.VenueOrderID != "" {
		return report.VenueOrderID
	}
	if report.ClientOrderID != "" {
		return string(report.ClientOrderID)
	}
	if report.ClientOrderIndex > 0 {
		return fmt.Sprintf("client-index:%d", report.ClientOrderIndex)
	}
	return "<unidentified>"
}
