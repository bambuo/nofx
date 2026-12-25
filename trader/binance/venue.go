package binance

import (
	"context"
	"fmt"

	tradingdomain "nofx/domain/trading"

	"github.com/shopspring/decimal"
)

var _ tradingdomain.ExecutionVenue = (*FuturesTrader)(nil)

// FormatQuantity 按交易对数量精度向下格式化数量。
func (t *FuturesTrader) FormatQuantity(ctx context.Context, instrument tradingdomain.InstrumentID, quantity tradingdomain.Quantity) (tradingdomain.FormattedQuantity, error) {
	precisionDecimals, err := t.symbolPrecision(ctx, instrument.Symbol)
	if err != nil {
		precisionDecimals = 3
	}
	precision, err := tradingdomain.NewPrecisionFromDecimals(int32(precisionDecimals))
	if err != nil {
		return tradingdomain.FormattedQuantity{}, err
	}
	aligned := precision.Align(quantity.Decimal(), tradingdomain.RoundDown)
	return tradingdomain.FormattedQuantity{Text: precision.Format(aligned), Value: aligned}, nil
}

func (t *FuturesTrader) formatPrice(ctx context.Context, symbol string, price decimal.Decimal) (string, error) {
	precisionDecimals, err := t.symbolPricePrecision(ctx, symbol)
	if err != nil {
		precisionDecimals = 2
	}
	precision, err := tradingdomain.NewPrecisionFromDecimals(int32(precisionDecimals))
	if err != nil {
		return "", err
	}
	return precision.Format(precision.Align(price, tradingdomain.RoundNearest)), nil
}

// OrderByClientIndex 在 Binance 上不支持按客户端序号查询。
func (t *FuturesTrader) OrderByClientIndex(context.Context, tradingdomain.InstrumentID, int64) (tradingdomain.OrderReport, error) {
	return tradingdomain.OrderReport{}, fmt.Errorf("client order index lookup is not supported by Binance")
}
