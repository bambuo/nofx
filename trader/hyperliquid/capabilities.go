package hyperliquid

import (
	"context"
	"fmt"

	tradingdomain "nofx/domain/trading"
)

var (
	_ tradingdomain.DerivativeVenue        = (*HyperliquidTrader)(nil)
	_ tradingdomain.ProtectionManager      = (*HyperliquidTrader)(nil)
	_ tradingdomain.ContractSettingsWriter = (*HyperliquidTrader)(nil)
	_ tradingdomain.OpenMarginReviewer     = (*HyperliquidTrader)(nil)
	_ tradingdomain.OrderBookReader        = (*HyperliquidTrader)(nil)
	_ tradingdomain.TradeHistoryReader     = (*HyperliquidTrader)(nil)
)

func (t *HyperliquidTrader) OrderCapabilities(context.Context, tradingdomain.InstrumentID) (tradingdomain.OrderCapabilities, error) {
	return tradingdomain.OrderCapabilities{
		OrderTypes: []tradingdomain.OrderType{tradingdomain.OrderTypeMarket, tradingdomain.OrderTypeLimit},
		Effects:    []tradingdomain.OrderEffect{tradingdomain.EffectOpen, tradingdomain.EffectClose},
	}, nil
}

func (t *HyperliquidTrader) ResolveOrder(ctx context.Context, instrument tradingdomain.InstrumentID, ref tradingdomain.OrderReference) (tradingdomain.OrderReport, error) {
	if err := ref.Validate(); err != nil {
		return tradingdomain.OrderReport{}, err
	}
	if ref.VenueOrderID != "" {
		return t.Order(ctx, instrument, ref.VenueOrderID)
	}
	return tradingdomain.OrderReport{}, tradingdomain.UnsupportedCapability("hyperliquid", tradingdomain.CapabilityOrderResolution, "client order index lookup is not supported")
}

func (t *HyperliquidTrader) CancelProtection(ctx context.Context, request tradingdomain.ProtectionCancelRequest) error {
	return t.CancelOrders(ctx, request.CancelOrderRequest())
}

// ApplyContractSettings submits the desired leverage and mode in the same exchange update.
func (t *HyperliquidTrader) ApplyContractSettings(ctx context.Context, instrument tradingdomain.InstrumentID, settings tradingdomain.ContractSettings) error {
	if err := settings.Validate(); err != nil {
		return err
	}
	cross := t.crossMargin()
	if settings.MarginMode != "" {
		if settings.Leverage <= 0 {
			return fmt.Errorf("Hyperliquid contract settings require leverage when changing margin mode")
		}
		cross = settings.MarginMode.IsCross()
	}
	if settings.Leverage <= 0 {
		return nil
	}
	coin := convertSymbolToHyperliquid(instrument.Symbol)
	if _, err := t.exchange.UpdateLeverage(ctx, settings.Leverage, coin, cross); err != nil {
		return tradingdomain.CapabilityUnavailable("hyperliquid", tradingdomain.CapabilityContractSettings, "contract settings update failed", err)
	}
	if settings.MarginMode != "" {
		t.setCrossMargin(cross)
	}
	return nil
}

func (t *HyperliquidTrader) ReviewOpenMargin(ctx context.Context, instrument tradingdomain.InstrumentID, mode tradingdomain.MarginMode) (tradingdomain.OpenMarginBasis, error) {
	snapshot, err := t.FreshAccountSnapshotForOpen(ctx, instrument, mode)
	if err != nil {
		return tradingdomain.OpenMarginBasis{}, err
	}
	basis, err := tradingdomain.NewOpenMarginBasis(snapshot)
	if err != nil {
		return tradingdomain.OpenMarginBasis{}, fmt.Errorf("hyperliquid margin review: %w", err)
	}
	return basis, nil
}
