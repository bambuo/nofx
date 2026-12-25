package gate

import (
	"testing"

	tradingdomain "nofx/domain/trading"

	"github.com/gateio/gateapi-go/v6"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestGateOpenResultReportsActualFill(t *testing.T) {
	instrument, err := tradingdomain.NewInstrumentID("gate", "BTCUSDT")
	require.NoError(t, err)
	base := tradingdomain.OrderReport{
		Instrument: instrument, Effect: tradingdomain.EffectOpen,
		PositionSide: tradingdomain.PositionLong, Side: tradingdomain.OrderBuy,
		State: tradingdomain.OrderUnknown,
	}
	result, err := gateOrderReport(gateapi.FuturesOrder{Id: 7, Status: "finished", FinishAs: "ioc", Size: 10, Left: 4, FillPrice: "95"}, base, decimal.RequireFromString("0.1"))
	require.NoError(t, err)
	require.Equal(t, "7", result.VenueOrderID)
	require.Equal(t, tradingdomain.OrderFilled, result.State)
	require.Equal(t, "0.6", result.FilledQuantity.String())
	require.Equal(t, "1", result.RequestedQuantity.String())
	require.Equal(t, "95", result.AverageFillPrice.String())

	open, err := gateOrderReport(gateapi.FuturesOrder{Id: 7, Status: "open", Size: -10, Left: 10}, base, decimal.RequireFromString("0.1"))
	require.NoError(t, err)
	require.Equal(t, tradingdomain.OrderOpen, open.State)
	require.Equal(t, "1", open.RequestedQuantity.String())
	require.False(t, open.HasFill())

	_, err = gateOrderReport(gateapi.FuturesOrder{Id: 7, Status: "finished", Size: 10, Left: 10}, base, decimal.RequireFromString("0.1"))
	require.Error(t, err)
}
