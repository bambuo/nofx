package trading

import (
	"testing"

	"github.com/shopspring/decimal"
)

func TestMoneyRejectsCurrencyMixing(t *testing.T) {
	usdt := NewMoney(decimal.RequireFromString("10.25"), "USDT")
	more, err := usdt.Add(NewMoney(decimal.RequireFromString("0.75"), "USDT"))
	if err != nil || more.Amount().String() != "11" {
		t.Fatalf("USDT add = %v, %v", more, err)
	}
	if _, err := usdt.Add(NewMoney(decimal.NewFromInt(1), "USDC")); err == nil {
		t.Fatal("expected mixed currency addition to fail")
	}
}

func TestMarketIntentsSeparateOrderSideFromPositionSide(t *testing.T) {
	qty, _ := NewQuantity(decimal.RequireFromString("0.125"))
	openShort, err := NewMarketOpenIntent("binance", "BTCUSDT", "client-1", PositionShort, qty, 5)
	if err != nil {
		t.Fatalf("NewMarketOpenIntent: %v", err)
	}
	if openShort.Side != OrderSell || openShort.PositionSide != PositionShort || openShort.Effect != EffectOpen || openShort.ReduceOnly {
		t.Fatalf("open short intent = %#v", openShort)
	}
	closeShort, err := NewMarketCloseIntent("binance", "BTCUSDT", "client-2", PositionShort, qty)
	if err != nil {
		t.Fatalf("NewMarketCloseIntent: %v", err)
	}
	if closeShort.Side != OrderBuy || closeShort.Effect != EffectClose || !closeShort.ReduceOnly {
		t.Fatalf("close short intent = %#v", closeShort)
	}
}

func TestOrderStateIsTotalAndPreservesUnknown(t *testing.T) {
	cases := map[string]OrderState{
		"new": OrderOpen, "OPEN": OrderOpen, "submitted": OrderPendingConfirmation,
		"partially_filled": OrderPartiallyFilled, "filled": OrderFilled,
		"CANCELLED": OrderCanceled, "rejected": OrderRejected, "expired": OrderExpired,
		"something_new": OrderUnknown, "": OrderUnknown,
	}
	for input, want := range cases {
		if got := ParseOrderState(input); got != want {
			t.Errorf("ParseOrderState(%q) = %q, want %q", input, got, want)
		}
	}
	qty, _ := NewQuantity(decimal.RequireFromString("0.4"))
	report := OrderReport{State: OrderCanceled, FilledQuantity: qty}
	if !report.HasFill() || !report.IsTerminal() {
		t.Fatalf("partial terminal report was misclassified: %#v", report)
	}
	unknown := OrderReport{State: OrderUnknown}
	if unknown.IsTerminal() {
		t.Fatal("unknown state must not be terminal")
	}
}
