package binance

import (
	"testing"

	"github.com/adshao/go-binance/v2/futures"
	"github.com/stretchr/testify/require"
)

func TestMarketOrderResultReportsActualFill(t *testing.T) {
	result := marketOrderResult(&futures.CreateOrderResponse{
		OrderID: 42, Symbol: "BTCUSDT", Status: futures.OrderStatusTypePartiallyFilled,
		OrigQuantity: "1.000", ExecutedQuantity: "0.4", AvgPrice: "99.5",
	})
	require.Equal(t, int64(42), result["orderId"])
	require.Equal(t, futures.OrderStatusTypePartiallyFilled, result["status"])
	require.Equal(t, 1.0, result["quantity"])
	require.Equal(t, 0.4, result["executedQty"])
	require.Equal(t, 99.5, result["avgPrice"])
}
