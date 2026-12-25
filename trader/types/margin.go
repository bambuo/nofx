package types

import (
	"strings"

	"github.com/shopspring/decimal"
)

// ParseMarginAmounts requires a positive reported equity and every nonnegative
// margin component. A reported zero is valid. Omitted fields cannot imply zero.
func ParseMarginAmounts(equity string, components ...string) (decimal.Decimal, decimal.Decimal, bool) {
	net, err := decimal.NewFromString(strings.TrimSpace(equity))
	if err != nil || !net.IsPositive() || len(components) == 0 {
		return decimal.Zero, decimal.Zero, false
	}
	used := decimal.Zero
	for _, component := range components {
		amount, err := decimal.NewFromString(strings.TrimSpace(component))
		if err != nil || amount.IsNegative() {
			return decimal.Zero, decimal.Zero, false
		}
		used = used.Add(amount)
	}
	return net, used, true
}
