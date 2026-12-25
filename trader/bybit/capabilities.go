package bybit

import (
	"context"
	"errors"
	"fmt"

	tradingdomain "nofx/domain/trading"
)

var (
	_ tradingdomain.DerivativeVenue          = (*BybitTrader)(nil)
	_ tradingdomain.AccountReader            = (*BybitTrader)(nil)
	_ tradingdomain.DerivativePositionReader = (*BybitTrader)(nil)
	_ tradingdomain.MarketQuoteReader        = (*BybitTrader)(nil)
	_ tradingdomain.DerivativeOrderExecutor  = (*BybitTrader)(nil)
	_ tradingdomain.OrderResolver            = (*BybitTrader)(nil)
	_ tradingdomain.OpenOrderReader          = (*BybitTrader)(nil)
	_ tradingdomain.OrderCanceler            = (*BybitTrader)(nil)
	_ tradingdomain.ProtectionManager        = (*BybitTrader)(nil)
	_ tradingdomain.ContractSettingsWriter   = (*BybitTrader)(nil)
	_ tradingdomain.OpenMarginReviewer       = (*BybitTrader)(nil)
	_ tradingdomain.OrderBookReader          = (*BybitTrader)(nil)
	_ tradingdomain.TradeHistoryReader       = (*BybitTrader)(nil)
)

func (t *BybitTrader) OrderCapabilities(context.Context, tradingdomain.InstrumentID) (tradingdomain.OrderCapabilities, error) {
	return tradingdomain.OrderCapabilities{
		OrderTypes: []tradingdomain.OrderType{tradingdomain.OrderTypeMarket, tradingdomain.OrderTypeLimit},
		Effects:    []tradingdomain.OrderEffect{tradingdomain.EffectOpen, tradingdomain.EffectClose},
	}, nil
}

func (t *BybitTrader) ResolveOrder(ctx context.Context, instrument tradingdomain.InstrumentID, ref tradingdomain.OrderReference) (tradingdomain.OrderReport, error) {
	if err := ref.Validate(); err != nil {
		return tradingdomain.OrderReport{}, err
	}
	if ref.VenueOrderID != "" {
		return t.Order(ctx, instrument, ref.VenueOrderID)
	}
	return tradingdomain.OrderReport{}, tradingdomain.UnsupportedCapability("bybit", tradingdomain.CapabilityOrderResolution, "client order index lookup is not supported")
}

func (t *BybitTrader) CancelProtection(ctx context.Context, request tradingdomain.ProtectionCancelRequest) error {
	return t.CancelOrders(ctx, request.CancelOrderRequest())
}

func (t *BybitTrader) ApplyContractSettings(ctx context.Context, instrument tradingdomain.InstrumentID, settings tradingdomain.ContractSettings) error {
	if err := settings.Validate(); err != nil {
		return err
	}
	var errs []error
	if settings.MarginMode != "" {
		if err := t.SetMarginMode(ctx, instrument, settings.MarginMode); err != nil {
			errs = append(errs, tradingdomain.CapabilityUnavailable("bybit", tradingdomain.CapabilityContractSettings, "margin mode update failed", err))
		}
	}
	if settings.Leverage > 0 {
		if err := t.SetLeverage(ctx, instrument, settings.Leverage); err != nil {
			errs = append(errs, tradingdomain.CapabilityUnavailable("bybit", tradingdomain.CapabilityContractSettings, "leverage update failed", err))
		}
	}
	return errors.Join(errs...)
}

func (t *BybitTrader) ReviewOpenMargin(ctx context.Context, _ tradingdomain.InstrumentID, _ tradingdomain.MarginMode) (tradingdomain.OpenMarginBasis, error) {
	snapshot, err := t.FreshAccountSnapshot(ctx)
	if err != nil {
		return tradingdomain.OpenMarginBasis{}, tradingdomain.CapabilityUnavailable("bybit", tradingdomain.CapabilityOpenMarginReview, "fresh margin snapshot failed", err)
	}
	basis, err := tradingdomain.NewOpenMarginBasis(snapshot)
	if err != nil {
		return tradingdomain.OpenMarginBasis{}, fmt.Errorf("bybit fresh margin review: %w", err)
	}
	return basis, nil
}
