package gate

import (
	"testing"

	"github.com/gateio/gateapi-go/v6"
	"github.com/stretchr/testify/require"
)

func TestGateOpenResultReportsActualFill(t *testing.T) {
	result, err := gateOpenResult(gateapi.FuturesOrder{Id: 7, Status: "finished", FinishAs: "ioc", Size: 10, Left: 4, FillPrice: "95"}, "BTCUSDT", 0.1)
	require.NoError(t, err)
	require.Equal(t, "7", result["orderId"])
	require.Equal(t, "FILLED", result["status"])
	require.InDelta(t, 0.6, result["executedQty"], 1e-12)
	require.InDelta(t, 1.0, result["quantity"], 1e-12)
	require.Equal(t, 95.0, result["avgPrice"])
	open, err := gateOpenResult(gateapi.FuturesOrder{Id: 7, Status: "open", Size: -10, Left: 10}, "BTCUSDT", 0.1)
	require.NoError(t, err)
	require.Equal(t, "NEW", open["status"])
	require.InDelta(t, 1.0, open["quantity"], 1e-12)
	require.NotContains(t, open, "executedQty")
	_, err = gateOpenResult(gateapi.FuturesOrder{Id: 7, Status: "finished", Size: 10, Left: 10}, "BTCUSDT", 0.1)
	require.Error(t, err)
}
