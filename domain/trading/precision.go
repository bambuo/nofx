package trading

import (
	"fmt"

	"github.com/shopspring/decimal"
)

// RoundingMode 定义交易所数量或价格对齐到步长时的舍入方向。
type RoundingMode uint8

const (
	RoundDown RoundingMode = iota
	RoundNearest
	RoundUp
)

// Precision 是交易所最小变动单位（stepSize、lotSize、tickSize 或小数位）的领域表示。
// 对齐过程完全使用十进制，避免二进制浮点误差把合法数量舍入到边界之外。
type Precision struct {
	step     decimal.Decimal
	decimals int32
}

// NewPrecisionFromStep 根据正步长创建精度规则。例如 0.001 会保留三位小数。
func NewPrecisionFromStep(step decimal.Decimal) (Precision, error) {
	if !step.IsPositive() {
		return Precision{}, fmt.Errorf("precision step must be greater than zero: %s", step)
	}
	decimals := int32(0)
	if exponent := step.Exponent(); exponent < 0 {
		decimals = -exponent
	}
	return Precision{step: step, decimals: decimals}, nil
}

// NewPrecisionFromDecimals 根据允许的小数位创建精度规则（步长为 10^-decimals）。
func NewPrecisionFromDecimals(decimals int32) (Precision, error) {
	if decimals < 0 || decimals > 18 {
		return Precision{}, fmt.Errorf("precision decimals must be between 0 and 18: %d", decimals)
	}
	step := decimal.New(1, -decimals)
	return Precision{step: step, decimals: decimals}, nil
}

func (p Precision) Step() decimal.Decimal { return p.step }
func (p Precision) Decimals() int32       { return p.decimals }
func (p Precision) IsZero() bool          { return !p.step.IsPositive() }

// Align 将十进制值对齐到精度步长。二进制浮点导入时产生的极接近整数噪声会先归并到
// 最近整数步，但仅限 1e-9 个步长以内；明显超过输入数量的值绝不会向上舍入。
func (p Precision) Align(value decimal.Decimal, mode RoundingMode) decimal.Decimal {
	if p.IsZero() {
		return value
	}
	ratio := value.Div(p.step)
	nearest := ratio.Round(0)
	if nearest.Sub(ratio).Abs().LessThan(decimal.RequireFromString("0.000000001")) {
		return nearest.Mul(p.step)
	}
	var units decimal.Decimal
	switch mode {
	case RoundUp:
		units = ratio.Ceil()
	case RoundNearest:
		units = nearest
	default:
		units = ratio.Floor()
	}
	return units.Mul(p.step)
}

func (p Precision) AlignQuantity(quantity Quantity, mode RoundingMode) Quantity {
	return Quantity{value: p.Align(quantity.value, mode)}
}

func (p Precision) AlignPrice(price Price, mode RoundingMode) Price {
	return Price{value: p.Align(price.value, mode)}
}

// Format 将已对齐的十进制值格式化为固定小数位文本，便于 API 传递且不经过 float64。
func (p Precision) Format(value decimal.Decimal) string {
	if p.IsZero() {
		return value.String()
	}
	return value.StringFixed(p.decimals)
}

// InstrumentRules 描述一个执行标的的数量/价格精度与最小下单约束。
// 零值字段表示交易所未提供该项约束，由调用方保留保守默认值。
type InstrumentRules struct {
	Instrument        InstrumentID
	QuantityPrecision Precision
	PricePrecision    Precision
	MinQuantity       Quantity
	MaxQuantity       Quantity
	MinNotional       Money
}

// Normalize 按交易规则对齐数量和价格。价格为零表示市价单，保持不变。
func (r InstrumentRules) Normalize(quantity Quantity, price Price, mode RoundingMode) (Quantity, Price, error) {
	if !r.QuantityPrecision.IsZero() {
		quantity = r.QuantityPrecision.AlignQuantity(quantity, mode)
	}
	if !r.MinQuantity.IsZero() && quantity.Decimal().LessThan(r.MinQuantity.Decimal()) {
		return Quantity{}, Price{}, fmt.Errorf("quantity %s is below minimum %s", quantity, r.MinQuantity)
	}
	if !r.MaxQuantity.IsZero() && quantity.Decimal().GreaterThan(r.MaxQuantity.Decimal()) {
		return Quantity{}, Price{}, fmt.Errorf("quantity %s exceeds maximum %s", quantity, r.MaxQuantity)
	}
	if !price.Decimal().IsZero() && !r.PricePrecision.IsZero() {
		price = r.PricePrecision.AlignPrice(price, mode)
	}
	if !r.MinNotional.Amount().IsZero() && !price.Decimal().IsZero() {
		notional := quantity.Decimal().Mul(price.Decimal())
		if notional.LessThan(r.MinNotional.Amount()) {
			return Quantity{}, Price{}, fmt.Errorf("notional %s is below minimum %s", notional, r.MinNotional)
		}
	}
	return quantity, price, nil
}
