package lighter

import (
	"context"
	"fmt"

	tradingdomain "nofx/domain/trading"
)

var (
	_ tradingdomain.DerivativeVenue        = (*LighterTraderV2)(nil)
	_ tradingdomain.ProtectionManager      = (*LighterTraderV2)(nil)
	_ tradingdomain.ContractSettingsWriter = (*LighterTraderV2)(nil)
	_ tradingdomain.OpenMarginReviewer     = (*LighterTraderV2)(nil)
	_ tradingdomain.OrderBookReader        = (*LighterTraderV2)(nil)
	_ tradingdomain.TradeHistoryReader     = (*LighterTraderV2)(nil)
)

func (t *LighterTraderV2) OrderCapabilities(context.Context, tradingdomain.InstrumentID) (tradingdomain.OrderCapabilities, error) {
	return tradingdomain.OrderCapabilities{
		OrderTypes: []tradingdomain.OrderType{tradingdomain.OrderTypeMarket, tradingdomain.OrderTypeLimit},
		Effects:    []tradingdomain.OrderEffect{tradingdomain.EffectOpen, tradingdomain.EffectClose},
	}, nil
}

func (t *LighterTraderV2) ResolveOrder(ctx context.Context, instrument tradingdomain.InstrumentID, ref tradingdomain.OrderReference) (tradingdomain.OrderReport, error) {
	if err := ref.Validate(); err != nil {
		return tradingdomain.OrderReport{}, err
	}
	if ref.ClientOrderIndex > 0 {
		return t.OrderByClientIndex(ctx, instrument, ref.ClientOrderIndex)
	}
	if ref.VenueOrderID != "" {
		return t.Order(ctx, instrument, ref.VenueOrderID)
	}
	return tradingdomain.OrderReport{}, fmt.Errorf("invalid empty order reference")
}

func (t *LighterTraderV2) CancelProtection(ctx context.Context, request tradingdomain.ProtectionCancelRequest) error {
	return t.CancelOrders(ctx, request.CancelOrderRequest())
}

// ApplyContractSettings submits target leverage and margin mode in one signed update.
func (t *LighterTraderV2) ApplyContractSettings(ctx context.Context, instrument tradingdomain.InstrumentID, settings tradingdomain.ContractSettings) error {
	if err := settings.Validate(); err != nil {
		return err
	}
	if settings.Leverage <= 0 || settings.MarginMode == "" {
		return tradingdomain.UnsupportedCapability("lighter", tradingdomain.CapabilityContractSettings, "a verified Lighter update requires leverage and margin mode together")
	}
	if err := t.updateLeverageAndMode(ctx, instrument, settings.Leverage, settings.MarginMode); err != nil {
		return tradingdomain.CapabilityUnavailable("lighter", tradingdomain.CapabilityContractSettings, "contract settings update failed", err)
	}
	t.rememberMarginMode(instrument.Symbol, settings.MarginMode)
	return nil
}

func (t *LighterTraderV2) ReviewOpenMargin(ctx context.Context, instrument tradingdomain.InstrumentID, mode tradingdomain.MarginMode) (tradingdomain.OpenMarginBasis, error) {
	snapshot, err := t.FreshAccountSnapshotForOpen(ctx, instrument, mode)
	if err != nil {
		return tradingdomain.OpenMarginBasis{}, err
	}
	basis, err := tradingdomain.NewOpenMarginBasis(snapshot)
	if err != nil {
		return tradingdomain.OpenMarginBasis{}, fmt.Errorf("lighter margin review: %w", err)
	}
	return basis, nil
}
