package okx

import (
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestOKXDecimalContractConversion(t *testing.T) {
	ctVal := decimal.RequireFromString("0.1")
	qty, err := okxBaseQuantityDecimal("3", ctVal)
	require.NoError(t, err)
	require.Equal(t, "0.3", qty.String())
	qty, err = okxBaseQuantityDecimal("0.03", decimal.RequireFromString("0.001"))
	require.NoError(t, err)
	require.Equal(t, "0.00003", qty.String())
	_, err = okxBaseQuantityDecimal("bad", ctVal)
	require.Error(t, err)
	_, err = okxBaseQuantityDecimal("3", decimal.Zero)
	require.Error(t, err)
}
