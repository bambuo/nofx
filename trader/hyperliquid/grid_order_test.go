package hyperliquid

import (
	"testing"

	tradingdomain "nofx/domain/trading"

	"github.com/shopspring/decimal"
	hl "github.com/sonirico/go-hyperliquid"
	"github.com/stretchr/testify/require"
)

func hyperliquidTestBase(symbol string) tradingdomain.OrderReport {
	instrument, _ := tradingdomain.NewInstrumentID("hyperliquid", symbol)
	return tradingdomain.OrderReport{
		Instrument: instrument, Side: tradingdomain.OrderBuy, Effect: tradingdomain.EffectOpen,
		State: tradingdomain.OrderUnknown,
	}
}

func TestGridOrderAcknowledgement(t *testing.T) {
	base := hyperliquidTestBase("BTCUSDT")
	submitted, err := tradingdomain.NewQuantity(decimal.RequireFromString("1"))
	require.NoError(t, err)
	result, err := orderAcknowledgementReport(base, hl.OrderStatus{Resting: &hl.OrderStatusResting{Oid: 123}}, submitted)
	require.NoError(t, err)
	require.Equal(t, "123", result.VenueOrderID)
	require.Equal(t, tradingdomain.OrderOpen, result.State)

	result, err = orderAcknowledgementReport(base, hl.OrderStatus{Filled: &hl.OrderStatusFilled{Oid: 456, TotalSz: "1", AvgPx: "99"}}, submitted)
	require.NoError(t, err)
	require.Equal(t, "456", result.VenueOrderID)
	require.Equal(t, tradingdomain.OrderFilled, result.State)
	require.Equal(t, "99", result.AverageFillPrice.String())
	require.Equal(t, "1", result.FilledQuantity.String())

	_, err = orderAcknowledgementReport(base, hl.OrderStatus{}, submitted)
	require.Error(t, err)
}

func TestGridQueryUsesExactOrder(t *testing.T) {
	instrument, err := tradingdomain.NewInstrumentID("hyperliquid", "BTCUSDT")
	require.NoError(t, err)
	response := &hl.OrderQueryResult{
		Status: hl.OrderQueryStatusSuccess,
		Order:  hl.OrderQueryResponse{Order: hl.QueriedOrder{Oid: 123, Coin: "BTC", OrigSz: "1", Sz: "0.6"}},
	}
	response.Order.Status = "open"
	result, err := hyperliquidOrderStatusReport(instrument, 123, response)
	require.NoError(t, err)
	require.Equal(t, tradingdomain.OrderPartiallyFilled, result.State)
	require.Equal(t, "0.4", result.FilledQuantity.String())
	response.Order.Status = "canceled"
	result, err = hyperliquidOrderStatusReport(instrument, 123, response)
	require.NoError(t, err)
	require.Equal(t, tradingdomain.OrderCanceled, result.State)
	require.Equal(t, "0.4", result.FilledQuantity.String())
	_, err = hyperliquidOrderStatusReport(instrument, 124, response)
	require.Error(t, err)
	response.Status = hl.OrderQueryStatusError
	_, err = hyperliquidOrderStatusReport(instrument, 123, response)
	require.Error(t, err)
}

func TestCloseAcknowledgement(t *testing.T) {
	base := hyperliquidTestBase("BTCUSDT")
	submitted, err := tradingdomain.NewQuantity(decimal.RequireFromString("1"))
	require.NoError(t, err)
	result, err := orderAcknowledgementReport(base, hl.OrderStatus{Filled: &hl.OrderStatusFilled{TotalSz: "0.4", AvgPx: "95", Oid: 777}}, submitted)
	require.NoError(t, err)
	require.Equal(t, "777", result.VenueOrderID)
	require.Equal(t, "0.4", result.FilledQuantity.String())
	require.Equal(t, "95", result.AverageFillPrice.String())
	pending, err := orderAcknowledgementReport(base, hl.OrderStatus{Resting: &hl.OrderStatusResting{Oid: 778}}, submitted)
	require.NoError(t, err)
	require.Equal(t, "778", pending.VenueOrderID)
	require.Equal(t, tradingdomain.OrderOpen, pending.State)
}

func TestOpenFillResultUsesExecutedQuantity(t *testing.T) {
	base := hyperliquidTestBase("BTCUSDT")
	result, err := openFillResult(base, hl.OrderStatus{Filled: &hl.OrderStatusFilled{TotalSz: "0.4", AvgPx: "99", Oid: 777}})
	require.NoError(t, err)
	require.Equal(t, "777", result.VenueOrderID)
	require.Equal(t, tradingdomain.OrderFilled, result.State)
	require.Equal(t, "0.4", result.FilledQuantity.String())
	require.Equal(t, "99", result.AverageFillPrice.String())
	_, err = openFillResult(base, hl.OrderStatus{Resting: &hl.OrderStatusResting{Oid: 778}})
	require.Error(t, err)
	_, err = openFillResult(base, hl.OrderStatus{Filled: &hl.OrderStatusFilled{TotalSz: "0", AvgPx: "99", Oid: 777}})
	require.Error(t, err)
	_, err = openFillResult(base, hl.OrderStatus{Filled: &hl.OrderStatusFilled{TotalSz: "0.4", AvgPx: "bad", Oid: 777}})
	require.Error(t, err)
	rejected := "rejected"
	_, err = openFillResult(base, hl.OrderStatus{Error: &rejected})
	require.Error(t, err)
}
