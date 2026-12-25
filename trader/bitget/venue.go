package bitget

import (
	"context"

	tradingdomain "nofx/domain/trading"
)

var _ tradingdomain.ExecutionVenue = (*BitgetTrader)(nil)

// FormatQuantity 按合约数量精度格式化数量。
func (t *BitgetTrader) FormatQuantity(ctx context.Context, instrument tradingdomain.InstrumentID, quantity tradingdomain.Quantity) (tradingdomain.FormattedQuantity, error) {
	_ = ctx
	precisionDecimals := int32(4)
	if contract, err := t.getContract(instrument.Symbol); err == nil {
		precisionDecimals = int32(contract.VolumePlace)
	}
	precision, err := tradingdomain.NewPrecisionFromDecimals(precisionDecimals)
	if err != nil {
		return tradingdomain.FormattedQuantity{}, err
	}
	aligned := precision.Align(quantity.Decimal(), tradingdomain.RoundNearest)
	return tradingdomain.FormattedQuantity{Text: precision.Format(aligned), Value: aligned}, nil
}
