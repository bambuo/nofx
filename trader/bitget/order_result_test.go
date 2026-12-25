package bitget

import (
	"testing"

	tradingdomain "nofx/domain/trading"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestBitgetAcceptedReportIsTypedOpenWithSubmittedQuantity(t *testing.T) {
	instrument, err := tradingdomain.NewInstrumentID("bitget", "BTCUSDT")
	require.NoError(t, err)
	base := tradingdomain.OrderReport{
		Instrument: instrument,
		Effect:     tradingdomain.EffectOpen,
		State:      tradingdomain.OrderUnknown,
	}
	formatted := tradingdomain.FormattedQuantity{Text: "0.2500", Value: decimal.RequireFromString("0.25")}
	report, err := bitgetAcceptedReport(base, "order-1", "client-1", formatted)
	require.NoError(t, err)
	require.Equal(t, tradingdomain.OrderOpen, report.State)
	require.Equal(t, "order-1", report.VenueOrderID)
	require.Equal(t, "0.25", report.RequestedQuantity.String())
	require.Equal(t, "client-1", report.ClientOrderID.String())

	closeBase := base
	closeBase.Effect = tradingdomain.EffectClose
	closeReport, err := bitgetAcceptedReport(closeBase, "order-2", "client-2", formatted)
	require.NoError(t, err)
	require.Equal(t, tradingdomain.OrderFilled, closeReport.State)

	_, err = bitgetAcceptedReport(base, "", "client-1", tradingdomain.FormattedQuantity{})
	require.Error(t, err)
}
