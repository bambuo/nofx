package aster

import (
	"context"
	"errors"
	"fmt"

	tradingdomain "nofx/domain/trading"
)

var (
	_ tradingdomain.DerivativeVenue          = (*AsterTrader)(nil)
	_ tradingdomain.AccountReader            = (*AsterTrader)(nil)
	_ tradingdomain.DerivativePositionReader = (*AsterTrader)(nil)
	_ tradingdomain.MarketQuoteReader        = (*AsterTrader)(nil)
	_ tradingdomain.DerivativeOrderExecutor  = (*AsterTrader)(nil)
	_ tradingdomain.OrderResolver            = (*AsterTrader)(nil)
	_ tradingdomain.OpenOrderReader          = (*AsterTrader)(nil)
	_ tradingdomain.OrderCanceler            = (*AsterTrader)(nil)
	_ tradingdomain.ProtectionManager        = (*AsterTrader)(nil)
	_ tradingdomain.ContractSettingsWriter   = (*AsterTrader)(nil)
	_ tradingdomain.OpenMarginReviewer       = (*AsterTrader)(nil)
	_ tradingdomain.OrderBookReader          = (*AsterTrader)(nil)
	_ tradingdomain.TradeHistoryReader       = (*AsterTrader)(nil)
)

func (t *AsterTrader) OrderCapabilities(context.Context, tradingdomain.InstrumentID) (tradingdomain.OrderCapabilities, error) {
	return tradingdomain.OrderCapabilities{
		OrderTypes: []tradingdomain.OrderType{tradingdomain.OrderTypeMarket, tradingdomain.OrderTypeLimit},
		Effects:    []tradingdomain.OrderEffect{tradingdomain.EffectOpen, tradingdomain.EffectClose},
	}, nil
}

func (t *AsterTrader) ResolveOrder(ctx context.Context, instrument tradingdomain.InstrumentID, ref tradingdomain.OrderReference) (tradingdomain.OrderReport, error) {
	if err := ref.Validate(); err != nil {
		return tradingdomain.OrderReport{}, err
	}
	if ref.VenueOrderID != "" {
		return t.Order(ctx, instrument, ref.VenueOrderID)
	}
	return tradingdomain.OrderReport{}, tradingdomain.UnsupportedCapability("aster", tradingdomain.CapabilityOrderResolution, "client order index lookup is not supported")
}

func (t *AsterTrader) CancelProtection(ctx context.Context, request tradingdomain.ProtectionCancelRequest) error {
	return t.CancelOrders(ctx, request.CancelOrderRequest())
}

func (t *AsterTrader) ApplyContractSettings(ctx context.Context, instrument tradingdomain.InstrumentID, settings tradingdomain.ContractSettings) error {
	if err := settings.Validate(); err != nil {
		return err
	}
	var errs []error
	if settings.MarginMode != "" {
		if err := t.SetMarginMode(ctx, instrument, settings.MarginMode); err != nil {
			errs = append(errs, tradingdomain.CapabilityUnavailable("aster", tradingdomain.CapabilityContractSettings, "margin mode update failed", err))
		}
	}
	if settings.Leverage > 0 {
		if err := t.SetLeverage(ctx, instrument, settings.Leverage); err != nil {
			errs = append(errs, tradingdomain.CapabilityUnavailable("aster", tradingdomain.CapabilityContractSettings, "leverage update failed", err))
		}
	}
	return errors.Join(errs...)
}

func (t *AsterTrader) ReviewOpenMargin(ctx context.Context, _ tradingdomain.InstrumentID, _ tradingdomain.MarginMode) (tradingdomain.OpenMarginBasis, error) {
	snapshot, err := t.FreshAccountSnapshot(ctx)
	if err != nil {
		return tradingdomain.OpenMarginBasis{}, tradingdomain.CapabilityUnavailable("aster", tradingdomain.CapabilityOpenMarginReview, "fresh margin snapshot failed", err)
	}
	basis, err := tradingdomain.NewOpenMarginBasis(snapshot)
	if err != nil {
		return tradingdomain.OpenMarginBasis{}, fmt.Errorf("aster fresh margin review: %w", err)
	}
	return basis, nil
}
