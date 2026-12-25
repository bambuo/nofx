package binance

import (
	"context"
	"errors"
	"fmt"

	tradingdomain "nofx/domain/trading"
)

var (
	_ tradingdomain.DerivativeVenue          = (*FuturesTrader)(nil)
	_ tradingdomain.AccountReader            = (*FuturesTrader)(nil)
	_ tradingdomain.DerivativePositionReader = (*FuturesTrader)(nil)
	_ tradingdomain.MarketQuoteReader        = (*FuturesTrader)(nil)
	_ tradingdomain.DerivativeOrderExecutor  = (*FuturesTrader)(nil)
	_ tradingdomain.OrderResolver            = (*FuturesTrader)(nil)
	_ tradingdomain.OpenOrderReader          = (*FuturesTrader)(nil)
	_ tradingdomain.OrderCanceler            = (*FuturesTrader)(nil)
	_ tradingdomain.ProtectionManager        = (*FuturesTrader)(nil)
	_ tradingdomain.ContractSettingsWriter   = (*FuturesTrader)(nil)
	_ tradingdomain.OpenMarginReviewer       = (*FuturesTrader)(nil)
	_ tradingdomain.OrderBookReader          = (*FuturesTrader)(nil)
	_ tradingdomain.TradeHistoryReader       = (*FuturesTrader)(nil)
)

func (t *FuturesTrader) OrderCapabilities(context.Context, tradingdomain.InstrumentID) (tradingdomain.OrderCapabilities, error) {
	return tradingdomain.OrderCapabilities{
		OrderTypes: []tradingdomain.OrderType{tradingdomain.OrderTypeMarket, tradingdomain.OrderTypeLimit},
		Effects:    []tradingdomain.OrderEffect{tradingdomain.EffectOpen, tradingdomain.EffectClose},
	}, nil
}

func (t *FuturesTrader) ResolveOrder(ctx context.Context, instrument tradingdomain.InstrumentID, ref tradingdomain.OrderReference) (tradingdomain.OrderReport, error) {
	if err := ref.Validate(); err != nil {
		return tradingdomain.OrderReport{}, err
	}
	if ref.VenueOrderID != "" {
		return t.Order(ctx, instrument, ref.VenueOrderID)
	}
	return tradingdomain.OrderReport{}, tradingdomain.UnsupportedCapability("binance", tradingdomain.CapabilityOrderResolution, "client order index lookup is not supported")
}

func (t *FuturesTrader) CancelProtection(ctx context.Context, request tradingdomain.ProtectionCancelRequest) error {
	return t.CancelOrders(ctx, request.CancelOrderRequest())
}

func (t *FuturesTrader) ApplyContractSettings(ctx context.Context, instrument tradingdomain.InstrumentID, settings tradingdomain.ContractSettings) error {
	if err := settings.Validate(); err != nil {
		return err
	}
	var errs []error
	if settings.MarginMode != "" {
		if err := t.SetMarginMode(ctx, instrument, settings.MarginMode); err != nil {
			errs = append(errs, tradingdomain.CapabilityUnavailable("binance", tradingdomain.CapabilityContractSettings, "margin mode update failed", err))
		}
	}
	if settings.Leverage > 0 {
		if err := t.SetLeverage(ctx, instrument, settings.Leverage); err != nil {
			errs = append(errs, tradingdomain.CapabilityUnavailable("binance", tradingdomain.CapabilityContractSettings, "leverage update failed", err))
		}
	}
	return errors.Join(errs...)
}

func (t *FuturesTrader) ReviewOpenMargin(ctx context.Context, _ tradingdomain.InstrumentID, _ tradingdomain.MarginMode) (tradingdomain.OpenMarginBasis, error) {
	snapshot, err := t.FreshAccountSnapshot(ctx)
	if err != nil {
		return tradingdomain.OpenMarginBasis{}, tradingdomain.CapabilityUnavailable("binance", tradingdomain.CapabilityOpenMarginReview, "fresh margin snapshot failed", err)
	}
	basis, err := tradingdomain.NewOpenMarginBasis(snapshot)
	if err != nil {
		return tradingdomain.OpenMarginBasis{}, fmt.Errorf("binance fresh margin review: %w", err)
	}
	return basis, nil
}
