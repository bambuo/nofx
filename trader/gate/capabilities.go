package gate

import (
	"context"
	"fmt"

	tradingdomain "nofx/domain/trading"
)

var (
	_ tradingdomain.DerivativeVenue        = (*GateTrader)(nil)
	_ tradingdomain.ProtectionManager      = (*GateTrader)(nil)
	_ tradingdomain.ContractSettingsWriter = (*GateTrader)(nil)
	_ tradingdomain.OpenMarginReviewer     = (*GateTrader)(nil)
	_ tradingdomain.OrderBookReader        = (*GateTrader)(nil)
	_ tradingdomain.TradeHistoryReader     = (*GateTrader)(nil)
)

func (t *GateTrader) OrderCapabilities(context.Context, tradingdomain.InstrumentID) (tradingdomain.OrderCapabilities, error) {
	return tradingdomain.OrderCapabilities{
		OrderTypes: []tradingdomain.OrderType{tradingdomain.OrderTypeMarket, tradingdomain.OrderTypeLimit},
		Effects:    []tradingdomain.OrderEffect{tradingdomain.EffectOpen, tradingdomain.EffectClose},
	}, nil
}

func (t *GateTrader) ResolveOrder(ctx context.Context, instrument tradingdomain.InstrumentID, ref tradingdomain.OrderReference) (tradingdomain.OrderReport, error) {
	if err := ref.Validate(); err != nil {
		return tradingdomain.OrderReport{}, err
	}
	if ref.VenueOrderID != "" {
		return t.Order(ctx, instrument, ref.VenueOrderID)
	}
	if ref.ClientOrderID != "" {
		return t.Order(ctx, instrument, gateClientText(ref.ClientOrderID))
	}
	return tradingdomain.OrderReport{}, tradingdomain.UnsupportedCapability("gate", tradingdomain.CapabilityOrderResolution, "client order index lookup is not supported")
}

func (t *GateTrader) CancelProtection(ctx context.Context, request tradingdomain.ProtectionCancelRequest) error {
	return t.CancelOrders(ctx, request.CancelOrderRequest())
}

func (t *GateTrader) ReviewOpenMargin(ctx context.Context, _ tradingdomain.InstrumentID, _ tradingdomain.MarginMode) (tradingdomain.OpenMarginBasis, error) {
	snapshot, err := t.FreshAccountSnapshot(ctx)
	if err != nil {
		return tradingdomain.OpenMarginBasis{}, tradingdomain.CapabilityUnavailable("gate", tradingdomain.CapabilityOpenMarginReview, "fresh margin snapshot failed", err)
	}
	basis, err := tradingdomain.NewOpenMarginBasis(snapshot)
	if err != nil {
		return tradingdomain.OpenMarginBasis{}, fmt.Errorf("gate fresh margin review: %w", err)
	}
	return basis, nil
}
