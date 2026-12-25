package kucoin

import (
	"context"
	"fmt"
	"math"
	"strings"

	tradingdomain "nofx/domain/trading"

	"github.com/shopspring/decimal"
)

func kucoinLotsFromDecimal(quantity, multiplier decimal.Decimal) (int64, error) {
	if !quantity.IsPositive() || !multiplier.IsPositive() {
		return 0, fmt.Errorf("invalid quantity %s or contract multiplier %s", quantity, multiplier)
	}
	lots := quantity.Div(multiplier).Floor().IntPart()
	if lots <= 0 {
		return 0, fmt.Errorf("quantity %s is below one contract of %s", quantity, multiplier)
	}
	return lots, nil
}

func kucoinLotsForContract(quantity decimal.Decimal, contract *KuCoinContract) (int64, error) {
	if contract == nil || contract.Multiplier <= 0 || math.IsNaN(contract.Multiplier) || math.IsInf(contract.Multiplier, 0) {
		return 0, fmt.Errorf("invalid KuCoin contract multiplier")
	}
	lots, err := kucoinLotsFromDecimal(quantity, decimal.NewFromFloat(contract.Multiplier))
	if err != nil {
		return 0, err
	}
	if contract.MaxOrderQty > 0 && float64(lots) > contract.MaxOrderQty {
		lots = int64(contract.MaxOrderQty)
	}
	return lots, nil
}

func kucoinClientOID(key tradingdomain.IdempotencyKey, prefix string) string {
	if value := strings.TrimSpace(key.String()); value != "" {
		return value
	}
	return fmt.Sprintf("%s%d", prefix, timeNowUnixNano())
}

// FormatQuantity 按整数合约张数格式化数量。
func (t *KuCoinTrader) FormatQuantity(ctx context.Context, instrument tradingdomain.InstrumentID, quantity tradingdomain.Quantity) (tradingdomain.FormattedQuantity, error) {
	contract, err := t.getContractContext(ctx, instrument.Symbol)
	if err != nil {
		return tradingdomain.FormattedQuantity{}, err
	}
	if !(contract.Multiplier > 0) || math.IsNaN(contract.Multiplier) || math.IsInf(contract.Multiplier, 0) {
		return tradingdomain.FormattedQuantity{}, fmt.Errorf("invalid KuCoin contract multiplier")
	}
	lots, err := kucoinLotsFromDecimal(quantity.Decimal(), decimal.NewFromFloat(contract.Multiplier))
	if err != nil {
		return tradingdomain.FormattedQuantity{}, err
	}
	value := decimal.NewFromInt(lots)
	return tradingdomain.FormattedQuantity{Text: value.String(), Value: value}, nil
}
