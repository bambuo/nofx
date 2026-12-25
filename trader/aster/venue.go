package aster

import (
	"context"
	"fmt"

	tradingdomain "nofx/domain/trading"

	"github.com/shopspring/decimal"
)

var _ tradingdomain.ExecutionVenue = (*AsterTrader)(nil)

// FormatQuantity 按交易所精度向下格式化数量。
func (t *AsterTrader) FormatQuantity(_ context.Context, instrument tradingdomain.InstrumentID, quantity tradingdomain.Quantity) (tradingdomain.FormattedQuantity, error) {
	prec, err := t.getPrecision(instrument.Symbol)
	if err != nil {
		return tradingdomain.FormattedQuantity{}, err
	}
	var precision tradingdomain.Precision
	if prec.StepSize > 0 {
		precision, err = tradingdomain.NewPrecisionFromStep(decimal.NewFromFloat(prec.StepSize))
	} else {
		precision, err = tradingdomain.NewPrecisionFromDecimals(int32(prec.QuantityPrecision))
	}
	if err != nil {
		return tradingdomain.FormattedQuantity{}, err
	}
	aligned := precision.Align(quantity.Decimal(), tradingdomain.RoundDown)
	return tradingdomain.FormattedQuantity{Text: aligned.String(), Value: aligned}, nil
}

// OrderByClientIndex 在 Aster 上不支持按客户端序号查询。
func (t *AsterTrader) OrderByClientIndex(context.Context, tradingdomain.InstrumentID, int64) (tradingdomain.OrderReport, error) {
	return tradingdomain.OrderReport{}, fmt.Errorf("client order index lookup is not supported by Aster")
}
