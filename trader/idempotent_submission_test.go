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

type countingVenue struct {
	*executionStub
	opens  int
	lookup *tradingdomain.OrderReport
}

func (s *countingVenue) SubmitOrder(ctx context.Context, intent tradingdomain.OrderIntent) (tradingdomain.OrderReport, error) {
	if intent.Effect == tradingdomain.EffectOpen {
		s.opens++
	}
	return s.executionStub.SubmitOrder(ctx, intent)
}

func (s *countingVenue) ResolveOrder(ctx context.Context, instrument tradingdomain.InstrumentID, ref tradingdomain.OrderReference) (tradingdomain.OrderReport, error) {
	if err := ref.Validate(); err != nil {
		return tradingdomain.OrderReport{}, err
	}
	if ref.VenueOrderID != "" {
		return s.executionStub.Order(ctx, instrument, ref.VenueOrderID)
	}
	return s.OrderByClientIndex(ctx, instrument, ref.ClientOrderIndex)
}

func (s *countingVenue) OrderByClientIndex(_ context.Context, instrument tradingdomain.InstrumentID, index int64) (tradingdomain.OrderReport, error) {
	if s.lookup == nil || s.lookup.ClientOrderIndex != index {
		return tradingdomain.OrderReport{}, errors.New("order not visible")
	}
	result := *s.lookup
	if result.Instrument.Venue == "" {
		result.Instrument = instrument
	}
	return result, nil
}

func newIdempotentTestTrader(t *testing.T, stub *countingVenue) *AutoTrader {
	t.Helper()
	st, err := store.New(filepath.Join(t.TempDir(), "orders.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return &AutoTrader{
		id: "trader-1", exchange: "binance", exchangeID: "exchange-account-1", store: st,
		execution: stub,
	}
}

func TestSubmitOrderPersistsAndReplaysTerminalReceipt(t *testing.T) {
	one := testQuantity(t, "1")
	stub := &countingVenue{executionStub: &executionStub{placed: tradingdomain.OrderReport{
		VenueOrderID: "101", State: tradingdomain.OrderFilled, RequestedQuantity: one,
		FilledQuantity: one, AverageFillPrice: testPrice(t, "100"),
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
	stub := &countingVenue{executionStub: &executionStub{
		placed: tradingdomain.OrderReport{
			State: tradingdomain.OrderPendingConfirmation, ClientOrderIndex: 9,
			RequestedQuantity: testQuantity(t, "1"),
		},
		placedErr: errors.New("ack timeout"),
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

	stub.lookup = &tradingdomain.OrderReport{
		ClientOrderIndex: 9, VenueOrderID: "55", State: tradingdomain.OrderFilled,
		FilledQuantity: testQuantity(t, "1"), AverageFillPrice: testPrice(t, "100"),
	}
	recovered, err := at.submitOrder(context.Background(), intent)
	require.NoError(t, err)
	require.Equal(t, "55", recovered.VenueOrderID)
	require.Equal(t, tradingdomain.OrderFilled, recovered.State)
	require.Equal(t, 1, stub.opens)
}
