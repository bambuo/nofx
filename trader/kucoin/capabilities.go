package kucoin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	tradingdomain "nofx/domain/trading"
)

var (
	_ tradingdomain.DerivativeVenue        = (*KuCoinTrader)(nil)
	_ tradingdomain.ProtectionManager      = (*KuCoinTrader)(nil)
	_ tradingdomain.ContractSettingsWriter = (*KuCoinTrader)(nil)
	_ tradingdomain.LeverageConfigurator   = (*KuCoinTrader)(nil)
	_ tradingdomain.OpenMarginReviewer     = (*KuCoinTrader)(nil)
	_ tradingdomain.OrderBookReader        = (*KuCoinTrader)(nil)
	_ tradingdomain.TradeHistoryReader     = (*KuCoinTrader)(nil)
)

func (t *KuCoinTrader) OrderCapabilities(context.Context, tradingdomain.InstrumentID) (tradingdomain.OrderCapabilities, error) {
	return tradingdomain.OrderCapabilities{
		OrderTypes: []tradingdomain.OrderType{tradingdomain.OrderTypeMarket, tradingdomain.OrderTypeLimit},
		Effects:    []tradingdomain.OrderEffect{tradingdomain.EffectOpen, tradingdomain.EffectClose},
	}, nil
}

func (t *KuCoinTrader) rememberConfiguredMarginMode(symbol string, mode tradingdomain.MarginMode) {
	t.marginConfigMutex.Lock()
	defer t.marginConfigMutex.Unlock()
	if t.configuredMarginModes == nil {
		t.configuredMarginModes = make(map[string]tradingdomain.MarginMode)
	}
	t.configuredMarginModes[symbol] = mode
}

func (t *KuCoinTrader) configuredMarginMode(symbol string) tradingdomain.MarginMode {
	t.marginConfigMutex.RLock()
	defer t.marginConfigMutex.RUnlock()
	if mode := t.configuredMarginModes[symbol]; mode != "" {
		return mode
	}
	return tradingdomain.MarginCross
}

// ApplyContractSettings uses the official symbol margin-mode switch and leverage endpoint.
func (t *KuCoinTrader) ApplyContractSettings(ctx context.Context, instrument tradingdomain.InstrumentID, settings tradingdomain.ContractSettings) error {
	if err := settings.Validate(); err != nil {
		return err
	}
	symbol := t.convertSymbol(instrument.Symbol)
	var errs []error
	if settings.MarginMode != "" {
		body := struct {
			Symbol     string `json:"symbol"`
			MarginMode string `json:"marginMode"`
		}{Symbol: symbol, MarginMode: strings.ToUpper(string(settings.MarginMode))}
		if _, err := t.doRequestContext(ctx, "POST", kucoinMarginModePath, body); err != nil {
			errs = append(errs, tradingdomain.CapabilityUnavailable("kucoin", tradingdomain.CapabilityContractSettings, "margin mode update failed", err))
		} else {
			t.rememberConfiguredMarginMode(instrument.Symbol, settings.MarginMode)
		}
	}
	if settings.Leverage > 0 {
		if err := t.SetLeverage(ctx, instrument, settings.Leverage); err != nil {
			errs = append(errs, tradingdomain.CapabilityUnavailable("kucoin", tradingdomain.CapabilityContractSettings, "leverage update failed", err))
		}
	}
	return errors.Join(errs...)
}

// OrderBook 查询 KuCoin 期货部分深度，并将合约张数换算为基础资产数量。
func (t *KuCoinTrader) OrderBook(ctx context.Context, instrument tradingdomain.InstrumentID, depth int) (tradingdomain.OrderBook, error) {
	size := 20
	if depth > 20 {
		size = 100
	}
	kucoinSymbol := t.convertSymbol(instrument.Symbol)
	path := fmt.Sprintf("/api/v1/level2/depth%d?symbol=%s", size, url.QueryEscape(kucoinSymbol))
	raw, err := t.doRequestContext(ctx, "GET", path, nil)
	if err != nil {
		return tradingdomain.OrderBook{}, fmt.Errorf("failed to get KuCoin order book: %w", err)
	}
	var data struct {
		Bids [][2]json.Number `json:"bids"`
		Asks [][2]json.Number `json:"asks"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return tradingdomain.OrderBook{}, fmt.Errorf("failed to parse KuCoin order book: %w", err)
	}
	contract, err := t.getContractContext(ctx, instrument.Symbol)
	if err != nil {
		return tradingdomain.OrderBook{}, fmt.Errorf("failed to get KuCoin contract: %w", err)
	}
	multiplierRaw := strconv.FormatFloat(contract.Multiplier, 'f', -1, 64)
	multiplier, err := kucoinDecimal(multiplierRaw)
	if err != nil || !multiplier.IsPositive() {
		return tradingdomain.OrderBook{}, fmt.Errorf("invalid KuCoin contract multiplier %q", multiplierRaw)
	}
	if depth <= 0 {
		depth = size
	}
	convert := func(rows [][2]json.Number) ([]tradingdomain.PriceLevel, error) {
		if len(rows) > depth {
			rows = rows[:depth]
		}
		levels := make([]tradingdomain.PriceLevel, 0, len(rows))
		for _, row := range rows {
			price, err := kucoinNumber(row[0])
			if err != nil {
				return nil, err
			}
			size, err := kucoinNumber(row[1])
			if err != nil {
				return nil, err
			}
			if !price.IsPositive() || !size.IsPositive() {
				return nil, fmt.Errorf("invalid KuCoin order book level")
			}
			priceValue, _ := tradingdomain.NewPrice(price)
			quantityValue, err := tradingdomain.NewQuantity(size.Mul(multiplier))
			if err != nil {
				return nil, err
			}
			levels = append(levels, tradingdomain.PriceLevel{Price: priceValue, Quantity: quantityValue})
		}
		return levels, nil
	}
	bids, err := convert(data.Bids)
	if err != nil {
		return tradingdomain.OrderBook{}, err
	}
	asks, err := convert(data.Asks)
	if err != nil {
		return tradingdomain.OrderBook{}, err
	}
	return tradingdomain.OrderBook{Instrument: instrument, Bids: bids, Asks: asks}, nil
}

func (t *KuCoinTrader) ResolveOrder(ctx context.Context, instrument tradingdomain.InstrumentID, ref tradingdomain.OrderReference) (tradingdomain.OrderReport, error) {
	if err := ref.Validate(); err != nil {
		return tradingdomain.OrderReport{}, err
	}
	if ref.VenueOrderID != "" {
		return t.Order(ctx, instrument, ref.VenueOrderID)
	}
	return tradingdomain.OrderReport{}, tradingdomain.UnsupportedCapability("kucoin", tradingdomain.CapabilityOrderResolution, "client order index lookup is not supported")
}

func (t *KuCoinTrader) CancelProtection(ctx context.Context, request tradingdomain.ProtectionCancelRequest) error {
	return t.CancelOrders(ctx, request.CancelOrderRequest())
}

func (t *KuCoinTrader) ReviewOpenMargin(ctx context.Context, _ tradingdomain.InstrumentID, _ tradingdomain.MarginMode) (tradingdomain.OpenMarginBasis, error) {
	snapshot, err := t.FreshAccountSnapshot(ctx)
	if err != nil {
		return tradingdomain.OpenMarginBasis{}, tradingdomain.CapabilityUnavailable("kucoin", tradingdomain.CapabilityOpenMarginReview, "fresh margin snapshot failed", err)
	}
	basis, err := tradingdomain.NewOpenMarginBasis(snapshot)
	if err != nil {
		return tradingdomain.OpenMarginBasis{}, fmt.Errorf("kucoin fresh margin review: %w", err)
	}
	return basis, nil
}
