package okx

import (
	"context"
	"errors"
	"fmt"

	tradingdomain "nofx/domain/trading"
)

var (
	_ tradingdomain.DerivativeVenue          = (*OKXTrader)(nil)
	_ tradingdomain.AccountReader            = (*OKXTrader)(nil)
	_ tradingdomain.DerivativePositionReader = (*OKXTrader)(nil)
	_ tradingdomain.MarketQuoteReader        = (*OKXTrader)(nil)
	_ tradingdomain.DerivativeOrderExecutor  = (*OKXTrader)(nil)
	_ tradingdomain.OrderResolver            = (*OKXTrader)(nil)
	_ tradingdomain.OpenOrderReader          = (*OKXTrader)(nil)
	_ tradingdomain.OrderCanceler            = (*OKXTrader)(nil)
	_ tradingdomain.ProtectionManager        = (*OKXTrader)(nil)
	_ tradingdomain.ContractSettingsWriter   = (*OKXTrader)(nil)
	_ tradingdomain.OpenMarginReviewer       = (*OKXTrader)(nil)
	_ tradingdomain.OrderBookReader          = (*OKXTrader)(nil)
	_ tradingdomain.TradeHistoryReader       = (*OKXTrader)(nil)
)

func (t *OKXTrader) OrderCapabilities(context.Context, tradingdomain.InstrumentID) (tradingdomain.OrderCapabilities, error) {
	return tradingdomain.OrderCapabilities{
		OrderTypes: []tradingdomain.OrderType{tradingdomain.OrderTypeMarket, tradingdomain.OrderTypeLimit},
		Effects:    []tradingdomain.OrderEffect{tradingdomain.EffectOpen, tradingdomain.EffectClose},
	}, nil
}

func (t *OKXTrader) ResolveOrder(ctx context.Context, instrument tradingdomain.InstrumentID, ref tradingdomain.OrderReference) (tradingdomain.OrderReport, error) {
	if err := ref.Validate(); err != nil {
		return tradingdomain.OrderReport{}, err
	}
	if ref.VenueOrderID != "" {
		return t.Order(ctx, instrument, ref.VenueOrderID)
	}
	return tradingdomain.OrderReport{}, tradingdomain.UnsupportedCapability("okx", tradingdomain.CapabilityOrderResolution, "client order index lookup is not supported")
}

func (t *OKXTrader) CancelProtection(ctx context.Context, request tradingdomain.ProtectionCancelRequest) error {
	return t.CancelOrders(ctx, request.CancelOrderRequest())
}

func (t *OKXTrader) ApplyContractSettings(ctx context.Context, instrument tradingdomain.InstrumentID, settings tradingdomain.ContractSettings) error {
	if err := settings.Validate(); err != nil {
		return err
	}
	var errs []error
	if settings.MarginMode != "" {
		if err := t.SetMarginMode(ctx, instrument, settings.MarginMode); err != nil {
			errs = append(errs, tradingdomain.CapabilityUnavailable("okx", tradingdomain.CapabilityContractSettings, "margin mode update failed", err))
		}
	}
	if settings.Leverage > 0 {
		if err := t.SetLeverage(ctx, instrument, settings.Leverage); err != nil {
			errs = append(errs, tradingdomain.CapabilityUnavailable("okx", tradingdomain.CapabilityContractSettings, "leverage update failed", err))
		}
	}
	return errors.Join(errs...)
}

func (t *OKXTrader) ReviewOpenMargin(ctx context.Context, _ tradingdomain.InstrumentID, _ tradingdomain.MarginMode) (tradingdomain.OpenMarginBasis, error) {
	snapshot, err := t.FreshAccountSnapshot(ctx)
	if err != nil {
		return tradingdomain.OpenMarginBasis{}, tradingdomain.CapabilityUnavailable("okx", tradingdomain.CapabilityOpenMarginReview, "fresh margin snapshot failed", err)
	}
	basis, err := tradingdomain.NewOpenMarginBasis(snapshot)
	if err != nil {
		return tradingdomain.OpenMarginBasis{}, fmt.Errorf("okx fresh margin review: %w", err)
	}
	return basis, nil
}
