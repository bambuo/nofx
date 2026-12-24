package hyperliquid

import (
	"nofx/trader/types"
	"testing"

	hl "github.com/sonirico/go-hyperliquid"
	"github.com/stretchr/testify/require"
)

func TestGridOrderAcknowledgement(t *testing.T) {
	req := &types.LimitOrderRequest{Symbol: "BTC", Side: "BUY"}
	result, err := gridLimitResult(req, 100, 1, hl.OrderStatus{Resting: &hl.OrderStatusResting{Oid: 123}})
	require.NoError(t, err)
	require.Equal(t, "123", result.OrderID)
	require.Equal(t, "NEW", result.Status)
	result, err = gridLimitResult(req, 100, 1, hl.OrderStatus{Filled: &hl.OrderStatusFilled{Oid: 456, TotalSz: "1", AvgPx: "99"}})
	require.NoError(t, err)
	require.Equal(t, "456", result.OrderID)
	require.Equal(t, "FILLED", result.Status)
	require.Equal(t, 99.0, result.AvgPrice)
	require.Equal(t, 1.0, result.ExecutedQty)
	_, err = gridLimitResult(req, 100, 1, hl.OrderStatus{})
	require.Error(t, err)
}

func TestGridQueryUsesExactOrder(t *testing.T) {
	response := &hl.OrderQueryResult{Status: hl.OrderQueryStatusSuccess, Order: hl.OrderQueryResponse{Order: hl.QueriedOrder{Oid: 123, Coin: "BTC", OrigSz: "1", Sz: "0.6"}, Status: "open"}}
	result, err := gridOrderStatus("BTC", 123, response)
	require.NoError(t, err)
	require.Equal(t, "PARTIALLY_FILLED", result["status"])
	require.Equal(t, 0.4, result["executedQty"])
	response.Order.Status = "canceled"
	result, err = gridOrderStatus("BTC", 123, response)
	require.NoError(t, err)
	require.Equal(t, "CANCELED", result["status"])
	require.Equal(t, 0.4, result["executedQty"])
	_, err = gridOrderStatus("BTC", 124, response)
	require.Error(t, err)
	response.Status = hl.OrderQueryStatusError
	_, err = gridOrderStatus("BTC", 123, response)
	require.Error(t, err)
}

func TestCloseAcknowledgement(t *testing.T) {
	result, err := closeResult("BTC", 1, hl.OrderStatus{Filled: &hl.OrderStatusFilled{TotalSz: "0.4", AvgPx: "95", Oid: 777}})
	require.NoError(t, err)
	require.Equal(t, "777", result["orderId"])
	require.Equal(t, 0.4, result["executedQty"])
	require.Equal(t, 95.0, result["avgPrice"])
	pending, err := closeResult("BTC", 1, hl.OrderStatus{Resting: &hl.OrderStatusResting{Oid: 778}})
	require.NoError(t, err)
	require.Equal(t, "778", pending["orderId"])
	require.Equal(t, "NEW", pending["status"])
}

func TestOpenFillResultUsesExecutedQuantity(t *testing.T) {
	result, err := openFillResult("BTC", hl.OrderStatus{Filled: &hl.OrderStatusFilled{TotalSz: "0.4", AvgPx: "99", Oid: 777}})
	require.NoError(t, err)
	require.Equal(t, "777", result["orderId"])
	require.Equal(t, "FILLED", result["status"])
	require.Equal(t, 0.4, result["executedQty"])
	require.Equal(t, 99.0, result["avgPrice"])
	_, err = openFillResult("BTC", hl.OrderStatus{Resting: &hl.OrderStatusResting{Oid: 778}})
	require.Error(t, err)
	_, err = openFillResult("BTC", hl.OrderStatus{Filled: &hl.OrderStatusFilled{TotalSz: "0", AvgPx: "99", Oid: 777}})
	require.Error(t, err)
	_, err = openFillResult("BTC", hl.OrderStatus{Filled: &hl.OrderStatusFilled{TotalSz: "0.4", AvgPx: "bad", Oid: 777}})
	require.Error(t, err)
	rejected := "rejected"
	_, err = openFillResult("BTC", hl.OrderStatus{Error: &rejected})
	require.Error(t, err)
}
