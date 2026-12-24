package bitget

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAcceptedOpenResultIsPendingWithSubmittedQuantity(t *testing.T) {
	result, err := acceptedOpenResult("order-1", "BTCUSDT", "0.25")
	require.NoError(t, err)
	require.Equal(t, "NEW", result["status"])
	require.Equal(t, "order-1", result["orderId"])
	require.Equal(t, 0.25, result["quantity"])
	_, err = acceptedOpenResult("order-1", "BTCUSDT", "0")
	require.Error(t, err)
	_, err = acceptedOpenResult("", "BTCUSDT", "0.25")
	require.Error(t, err)
}
