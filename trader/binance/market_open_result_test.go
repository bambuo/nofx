package binance

import (
	"testing"

	tradingdomain "nofx/domain/trading"

	"github.com/adshao/go-binance/v2/futures"
	"github.com/stretchr/testify/require"
)

func TestMarketOrderResultReportsActualFill(t *testing.T) {
	instrument, err := tradingdomain.NewInstrumentID("binance", "BTCUSDT")
	require.NoError(t, err)
	base := tradingdomain.OrderReport{Instrument: instrument, State: tradingdomain.OrderUnknown}
	result, err := marketOrderResult(base, &futures.CreateOrderResponse{
		OrderID: 42, Symbol: "BTCUSDT", Status: futures.OrderStatusTypePartiallyFilled,
		OrigQuantity: "1.000", ExecutedQuantity: "0.4", AvgPrice: "99.5",
	})
	require.NoError(t, err)
	require.Equal(t, "42", result.VenueOrderID)
	require.Equal(t, tradingdomain.OrderPartiallyFilled, result.State)
	require.Equal(t, "1", result.RequestedQuantity.String())
	require.Equal(t, "0.4", result.FilledQuantity.String())
	require.Equal(t, "99.5", result.AverageFillPrice.String())

	_, err = marketOrderResult(base, nil)
	require.Error(t, err)
}
