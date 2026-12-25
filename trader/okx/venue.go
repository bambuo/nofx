package okx

import (
	"context"
	"fmt"
	"math"
	"strings"

	tradingdomain "nofx/domain/trading"

	"github.com/shopspring/decimal"
)

var _ tradingdomain.ExecutionVenue = (*OKXTrader)(nil)

func okxCtValDecimal(inst *OKXInstrument) (decimal.Decimal, error) {
	if inst == nil || !(inst.CtVal > 0) || math.IsNaN(inst.CtVal) || math.IsInf(inst.CtVal, 0) {
		return decimal.Zero, fmt.Errorf("invalid OKX contract value")
	}
	return decimal.NewFromFloat(inst.CtVal), nil
}

func okxClientOrderID(key tradingdomain.IdempotencyKey) string {
	if value := strings.TrimSpace(key.String()); value != "" {
		return value
	}
	return genOkxClOrdID()
}

// FormatQuantity 将基础资产数量转换为交易所合约张数并精确格式化。
func (t *OKXTrader) FormatQuantity(ctx context.Context, instrument tradingdomain.InstrumentID, quantity tradingdomain.Quantity) (tradingdomain.FormattedQuantity, error) {
	inst, err := t.getInstrumentContext(ctx, instrument.Symbol)
	if err != nil {
		return tradingdomain.FormattedQuantity{}, err
	}
	ctVal, err := okxCtValDecimal(inst)
	if err != nil {
		return tradingdomain.FormattedQuantity{}, err
	}
	if !(inst.LotSz > 0) || math.IsNaN(inst.LotSz) || math.IsInf(inst.LotSz, 0) {
		return tradingdomain.FormattedQuantity{}, fmt.Errorf("invalid OKX lot size %v", inst.LotSz)
	}
	lotSize := decimal.NewFromFloat(inst.LotSz)
	precision, err := tradingdomain.NewPrecisionFromStep(lotSize)
	if err != nil {
		return tradingdomain.FormattedQuantity{}, err
	}
	contracts := quantity.Decimal().Div(ctVal)
	aligned := precision.Align(contracts, tradingdomain.RoundDown)
	return tradingdomain.FormattedQuantity{Text: precision.Format(aligned), Value: aligned}, nil
}
