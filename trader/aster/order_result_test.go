package aster

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIOCExecutionResultUsesActualFill(t *testing.T) {
	result, err := executionResult(map[string]any{"orderId": float64(7), "status": "EXPIRED", "executedQty": "0.4", "origQty": "1.0", "avgPrice": "99.5"})
	require.NoError(t, err)
	require.Equal(t, "FILLED", result["status"])
	require.Equal(t, 0.4, result["executedQty"])
	require.Equal(t, 1.0, result["quantity"])
	require.Equal(t, 99.5, result["avgPrice"])
	pending, err := executionResult(map[string]any{"orderId": 8, "status": "NEW", "executedQty": "0", "origQty": "0.5"})
	require.NoError(t, err)
	require.Equal(t, "NEW", pending["status"])
	require.Equal(t, 0.5, pending["quantity"])
	_, err = executionResult(map[string]any{"orderId": 9, "status": "EXPIRED", "executedQty": "0"})
	require.Error(t, err)
}

func TestProtectiveOrdersAreReduceOnly(t *testing.T) {
	for _, orderType := range []string{"STOP_MARKET", "TAKE_PROFIT_MARKET"} {
		params := protectiveOrderParams("BTCUSDT", orderType, "SELL", "49000", "0.5")
		require.Equal(t, "true", params["reduceOnly"])
		require.Equal(t, "BOTH", params["positionSide"])
		require.Equal(t, "GTC", params["timeInForce"])
		require.Equal(t, orderType, params["type"])
	}
}
