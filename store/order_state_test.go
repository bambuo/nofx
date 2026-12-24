package store

import (
	"path/filepath"
	"testing"

	tradingdomain "nofx/domain/trading"
)

func TestOrderStoreRejectsTerminalRegressionAndClientKeyReuse(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "orders.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	orders := st.Order()
	order := &TraderOrder{
		TraderID: "trader-1", ExchangeID: "exchange-1", ExchangeType: "binance",
		ExchangeOrderID: "venue-1", ClientOrderID: "idem-key-1", Symbol: "BTCUSDT",
		Side: "BUY", Type: "MARKET", Quantity: 1, Status: tradingdomain.OrderFilled.String(),
		FilledQuantity: 1, AvgFillPrice: 100, CreatedAt: 1, UpdatedAt: 1,
	}
	if err := orders.CreateOrder(order); err != nil {
		t.Fatal(err)
	}
	if err := orders.UpdateOrderStatus(order.ID, tradingdomain.OrderCanceled.String(), 0, 0, 0); err == nil {
		t.Fatal("expected terminal FILLED -> CANCELED regression to be rejected")
	}
	if err := orders.UpdateOrderStatus(order.ID, tradingdomain.OrderFilled.String(), 0.5, 100, 0); err == nil {
		t.Fatal("expected cumulative fill quantity regression to be rejected")
	}
	if err := orders.UpdateOrderReceipt("trader-1", "idem-key-1", "venue-1", tradingdomain.OrderPartiallyFilled.String(), 0.5, 100, 0); err == nil {
		t.Fatal("expected terminal receipt regression to be rejected")
	}
	duplicate := *order
	duplicate.ID = 0
	duplicate.ExchangeOrderID = "venue-2"
	if err := orders.CreateOrder(&duplicate); err == nil {
		t.Fatal("expected duplicate client order ID to violate the unique ledger key")
	}
}
