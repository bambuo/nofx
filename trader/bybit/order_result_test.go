package bybit

import (
	"testing"

	tradingdomain "nofx/domain/trading"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestOpenAcknowledgementIncludesSubmittedQuantity(t *testing.T) {
	instrument, err := tradingdomain.NewInstrumentID("bybit", "BTCUSDT")
	require.NoError(t, err)
	base := tradingdomain.OrderReport{Instrument: instrument, Effect: tradingdomain.EffectOpen}
	submitted, err := tradingdomain.NewQuantity(decimal.RequireFromString("0.35"))
	require.NoError(t, err)
	result, err := bybitAcceptedReport(base, "abc", submitted)
	require.NoError(t, err)
	require.Equal(t, "abc", result.VenueOrderID)
	require.Equal(t, tradingdomain.OrderOpen, result.State)
	require.Equal(t, "0.35", result.RequestedQuantity.String())

	zero, err := tradingdomain.NewQuantity(decimal.Zero)
	require.NoError(t, err)
	_, err = bybitAcceptedReport(base, "abc", zero)
	require.Error(t, err)
}
