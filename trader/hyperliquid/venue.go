package hyperliquid

import (
	"context"
	"fmt"
	"strings"

	tradingdomain "nofx/domain/trading"
)

var _ tradingdomain.ExecutionVenue = (*HyperliquidTrader)(nil)

// FormatQuantity 按币种数量精度向下格式化数量。
func (t *HyperliquidTrader) FormatQuantity(_ context.Context, instrument tradingdomain.InstrumentID, quantity tradingdomain.Quantity) (tradingdomain.FormattedQuantity, error) {
	coin := convertSymbolToHyperliquid(instrument.Symbol)
	decimals := t.getSzDecimals(coin)
	if strings.HasPrefix(coin, "xyz:") {
		decimals = t.getXyzSzDecimals(coin)
	}
	precision, err := tradingdomain.NewPrecisionFromDecimals(int32(decimals))
	if err != nil {
		return tradingdomain.FormattedQuantity{}, fmt.Errorf("invalid Hyperliquid size precision: %w", err)
	}
	aligned := precision.Align(quantity.Decimal(), tradingdomain.RoundDown)
	return tradingdomain.FormattedQuantity{Text: precision.Format(aligned), Value: aligned}, nil
}
