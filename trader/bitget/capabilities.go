package bitget

import (
	"context"
	"errors"
	"fmt"

	tradingdomain "nofx/domain/trading"
)

var (
	_ tradingdomain.DerivativeVenue          = (*BitgetTrader)(nil)
	_ tradingdomain.AccountReader            = (*BitgetTrader)(nil)
	_ tradingdomain.DerivativePositionReader = (*BitgetTrader)(nil)
	_ tradingdomain.MarketQuoteReader        = (*BitgetTrader)(nil)
	_ tradingdomain.DerivativeOrderExecutor  = (*BitgetTrader)(nil)
	_ tradingdomain.OrderResolver            = (*BitgetTrader)(nil)
	_ tradingdomain.OpenOrderReader          = (*BitgetTrader)(nil)
	_ tradingdomain.OrderCanceler            = (*BitgetTrader)(nil)
	_ tradingdomain.ProtectionManager        = (*BitgetTrader)(nil)
	_ tradingdomain.ContractSettingsWriter   = (*BitgetTrader)(nil)
	_ tradingdomain.OpenMarginReviewer       = (*BitgetTrader)(nil)
	_ tradingdomain.OrderBookReader          = (*BitgetTrader)(nil)
	_ tradingdomain.TradeHistoryReader       = (*BitgetTrader)(nil)
)

func (t *BitgetTrader) OrderCapabilities(context.Context, tradingdomain.InstrumentID) (tradingdomain.OrderCapabilities, error) {
	return tradingdomain.OrderCapabilities{
		OrderTypes: []tradingdomain.OrderType{tradingdomain.OrderTypeMarket, tradingdomain.OrderTypeLimit},
		Effects:    []tradingdomain.OrderEffect{tradingdomain.EffectOpen, tradingdomain.EffectClose},
	}, nil
}

func (t *BitgetTrader) ResolveOrder(ctx context.Context, instrument tradingdomain.InstrumentID, ref tradingdomain.OrderReference) (tradingdomain.OrderReport, error) {
	if err := ref.Validate(); err != nil {
		return tradingdomain.OrderReport{}, err
	}
	if ref.VenueOrderID != "" {
		return t.Order(ctx, instrument, ref.VenueOrderID)
	}
	return tradingdomain.OrderReport{}, tradingdomain.UnsupportedCapability("bitget", tradingdomain.CapabilityOrderResolution, "client order index lookup is not supported")
}

func (t *BitgetTrader) CancelProtection(ctx context.Context, request tradingdomain.ProtectionCancelRequest) error {
	return t.CancelOrders(ctx, request.CancelOrderRequest())
}

func (t *BitgetTrader) ApplyContractSettings(ctx context.Context, instrument tradingdomain.InstrumentID, settings tradingdomain.ContractSettings) error {
	if err := settings.Validate(); err != nil {
		return err
	}
	var errs []error
	if settings.MarginMode != "" {
		if err := t.SetMarginMode(ctx, instrument, settings.MarginMode); err != nil {
			errs = append(errs, tradingdomain.CapabilityUnavailable("bitget", tradingdomain.CapabilityContractSettings, "margin mode update failed", err))
		}
	}
	if settings.Leverage > 0 {
		if err := t.SetLeverage(ctx, instrument, settings.Leverage); err != nil {
			errs = append(errs, tradingdomain.CapabilityUnavailable("bitget", tradingdomain.CapabilityContractSettings, "leverage update failed", err))
		}
	}
	return errors.Join(errs...)
}

func (t *BitgetTrader) ReviewOpenMargin(ctx context.Context, _ tradingdomain.InstrumentID, _ tradingdomain.MarginMode) (tradingdomain.OpenMarginBasis, error) {
	snapshot, err := t.FreshAccountSnapshot(ctx)
	if err != nil {
		return tradingdomain.OpenMarginBasis{}, tradingdomain.CapabilityUnavailable("bitget", tradingdomain.CapabilityOpenMarginReview, "fresh margin snapshot failed", err)
	}
	basis, err := tradingdomain.NewOpenMarginBasis(snapshot)
	if err != nil {
		return tradingdomain.OpenMarginBasis{}, fmt.Errorf("bitget fresh margin review: %w", err)
	}
	return basis, nil
}
