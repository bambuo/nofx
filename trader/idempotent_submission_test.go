package trader

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	tradingdomain "nofx/domain/trading"
	"nofx/store"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type countingMapVenue struct {
	*venueMapStub
	opens  int
	lookup *LimitOrderResult
}

func (s *countingMapVenue) OpenLong(symbol string, qty float64, leverage int) (map[string]any, error) {
	s.opens++
	return s.venueMapStub.OpenLong(symbol, qty, leverage)
}

func (s *countingMapVenue) OrderByClientIndex(_ string, index int64) (*LimitOrderResult, error) {
	if s.lookup == nil || s.lookup.ClientOrderIndex != index {
		return nil, errors.New("order not visible")
	}
	result := *s.lookup
	return &result, nil
}

func newIdempotentTestTrader(t *testing.T, stub *countingMapVenue) *AutoTrader {
	t.Helper()
	st, err := store.New(filepath.Join(t.TempDir(), "orders.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return &AutoTrader{
		id: "trader-1", exchange: "binance", exchangeID: "exchange-account-1", store: st,
		execution: newLegacyVenue(stub, "binance"),
	}
}

func TestSubmitOrderPersistsAndReplaysTerminalReceipt(t *testing.T) {
	stub := &countingMapVenue{venueMapStub: &venueMapStub{submitResult: map[string]any{
		"orderId": "101", "status": "FILLED", "executedQty": "1", "avgPrice": "100",
	}}}
	at := newIdempotentTestTrader(t, stub)
	quantity, _ := tradingdomain.NewQuantity(decimal.RequireFromString("1"))
	intent, err := tradingdomain.NewMarketOpenIntent("binance", "BTCUSDT", "open-key-101", tradingdomain.PositionLong, quantity, 3)
	require.NoError(t, err)

	first, err := at.submitOrder(context.Background(), intent)
	require.NoError(t, err)
	require.Equal(t, tradingdomain.OrderFilled, first.State)
	require.Equal(t, 1, stub.opens)
	stored, err := at.store.Order().GetOrderByClientOrderID(at.id, intent.ClientOrderID.String())
	require.NoError(t, err)
	require.NotNil(t, stored)
	require.Equal(t, "101", stored.ExchangeOrderID)
	require.Equal(t, tradingdomain.OrderFilled.String(), stored.Status)
	require.Equal(t, 1.0, stored.FilledQuantity)

	second, err := at.submitOrder(context.Background(), intent)
	require.NoError(t, err)
	require.Equal(t, first.VenueOrderID, second.VenueOrderID)
	require.Equal(t, first.FilledQuantity.String(), second.FilledQuantity.String())
	require.Equal(t, 1, stub.opens, "duplicate submission must reuse the persisted terminal receipt")
}

func TestSubmitOrderBlocksDuplicateWhileAcknowledgementUnknown(t *testing.T) {
	stub := &countingMapVenue{venueMapStub: &venueMapStub{
		submitResult: map[string]any{"client_order_index": int64(9), "status": "submitted", "quantity": 1.0},
		submitErr:    errors.New("ack timeout"),
	}}
	at := newIdempotentTestTrader(t, stub)
	quantity, _ := tradingdomain.NewQuantity(decimal.RequireFromString("1"))
	intent, err := tradingdomain.NewMarketOpenIntent("binance", "ETHUSDT", "open-key-timeout", tradingdomain.PositionLong, quantity, 2)
	require.NoError(t, err)

	report, err := at.submitOrder(context.Background(), intent)
	require.ErrorContains(t, err, "ack timeout")
	require.Equal(t, tradingdomain.OrderPendingConfirmation, report.State)
	require.Equal(t, 1, stub.opens)

	_, err = at.submitOrder(context.Background(), intent)
	require.ErrorIs(t, err, ErrIdempotentOrderPending)
	require.Equal(t, 1, stub.opens, "unknown acknowledgement must never trigger an automatic resubmission")

	// 结果未知期间通过持久化的客户端索引恢复终态回执，无需重新下单。
	stub.lookup = &LimitOrderResult{ClientOrderIndex: 9, OrderID: "55", Status: "FILLED", ExecutedQty: 1, AvgPrice: 100}
	recovered, err := at.submitOrder(context.Background(), intent)
	require.NoError(t, err)
	require.Equal(t, "55", recovered.VenueOrderID)
	require.Equal(t, tradingdomain.OrderFilled, recovered.State)
	require.Equal(t, 1, stub.opens)
}
