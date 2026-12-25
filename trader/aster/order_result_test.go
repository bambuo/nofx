package aster

import (
	"testing"

	tradingdomain "nofx/domain/trading"

	"github.com/stretchr/testify/require"
)

func TestIOCExecutionResultUsesActualFill(t *testing.T) {
	instrument, err := tradingdomain.NewInstrumentID("aster", "BTCUSDT")
	require.NoError(t, err)
	base := tradingdomain.OrderReport{Instrument: instrument, State: tradingdomain.OrderUnknown}
	result, err := executionResult(base, asterOrderResponse{
		OrderID: "7", Status: "EXPIRED", ExecutedQty: "0.4", OrigQty: "1.0", AvgPrice: "99.5",
	})
	require.NoError(t, err)
	require.Equal(t, tradingdomain.OrderFilled, result.State)
	require.Equal(t, "0.4", result.FilledQuantity.String())
	require.Equal(t, "1", result.RequestedQuantity.String())
	require.Equal(t, "99.5", result.AverageFillPrice.String())
	require.Equal(t, "7", result.VenueOrderID)

	pending, err := executionResult(base, asterOrderResponse{OrderID: "8", Status: "NEW", ExecutedQty: "0", OrigQty: "0.5"})
	require.NoError(t, err)
	require.Equal(t, tradingdomain.OrderOpen, pending.State)
	require.Equal(t, "0.5", pending.RequestedQuantity.String())
	require.False(t, pending.HasFill())

	_, err = executionResult(base, asterOrderResponse{OrderID: "9", Status: "EXPIRED", ExecutedQty: "0"})
	require.Error(t, err)
}

func TestProtectiveOrdersAreReduceOnly(t *testing.T) {
	for _, orderType := range []string{"STOP_MARKET", "TAKE_PROFIT_MARKET"} {
		params := protectiveOrderParams("BTCUSDT", orderType, "SELL", "49000", "0.5")
		require.Equal(t, "true", params.Get("reduceOnly"))
		require.Equal(t, "BOTH", params.Get("positionSide"))
		require.Equal(t, "GTC", params.Get("timeInForce"))
		require.Equal(t, orderType, params.Get("type"))
	}
}
