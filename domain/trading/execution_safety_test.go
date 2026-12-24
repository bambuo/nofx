package trading

import (
	"strings"
	"testing"

	"github.com/shopspring/decimal"
)

func TestIdempotencyKeyValidationAndDeterministicDerivation(t *testing.T) {
	first := DeriveIdempotencyKey("open", "trader-1", "cycle-7", "BTCUSDT")
	second := DeriveIdempotencyKey("open", "trader-1", "cycle-7", "BTCUSDT")
	other := DeriveIdempotencyKey("open", "trader-1", "cycle-8", "BTCUSDT")
	if first != second || first == other {
		t.Fatalf("derived keys are not deterministic and distinct: %q %q %q", first, second, other)
	}
	if len(first) > MaxIdempotencyKeyLength || strings.ContainsAny(string(first), ": /#") {
		t.Fatalf("derived key is not venue safe: %q", first)
	}
	if _, err := NewIdempotencyKey("bad key"); err == nil {
		t.Fatal("expected invalid characters to be rejected")
	}
	if _, err := NewIdempotencyKey(strings.Repeat("x", MaxIdempotencyKeyLength+1)); err == nil {
		t.Fatal("expected oversized key to be rejected")
	}
	qty, _ := NewQuantity(decimal.RequireFromString("1"))
	if _, err := NewMarketOpenIntent("okx", "BTC-USDT-SWAP", "", PositionLong, qty, 2); err == nil {
		t.Fatal("order intent must require an idempotency key")
	}
}

func TestPrecisionUsesDecimalRoundingAndFormatting(t *testing.T) {
	step := decimal.RequireFromString("0.001")
	precision, err := NewPrecisionFromStep(step)
	if err != nil {
		t.Fatal(err)
	}
	value := decimal.RequireFromString("1.2349")
	if got := precision.Align(value, RoundDown).String(); got != "1.234" {
		t.Fatalf("round down = %s, want 1.234", got)
	}
	if got := precision.Align(value, RoundUp).String(); got != "1.235" {
		t.Fatalf("round up = %s, want 1.235", got)
	}
	if got := precision.Align(decimal.RequireFromString("1.2351"), RoundNearest).String(); got != "1.235" {
		t.Fatalf("round nearest = %s, want 1.235", got)
	}
	if got := precision.Format(decimal.RequireFromString("1.234")); got != "1.234" {
		t.Fatalf("format = %q", got)
	}
	qty, _ := NewQuantity(decimal.RequireFromString("1.2349"))
	priceStr := decimal.RequireFromString("101.27")
	price, _ := NewPrice(priceStr)
	qty, price, err = (InstrumentRules{Instrument: InstrumentID{Venue: "okx", Symbol: "BTC"}, QuantityPrecision: precision}).Normalize(qty, price, RoundDown)
	if err != nil {
		t.Fatal(err)
	}
	if qty.String() != "1.234" || price.String() != "101.27" {
		t.Fatalf("normalized qty=%s price=%s", qty, price)
	}
}

func TestOrderStateMachineRejectsRegressionAndQuantityShrink(t *testing.T) {
	if state, err := TransitionOrder(OrderSubmitted, OrderPartiallyFilled); err != nil || state != OrderPartiallyFilled {
		t.Fatalf("submitted -> partial = %s, %v", state, err)
	}
	if _, err := TransitionOrder(OrderFilled, OrderOpen); err == nil {
		t.Fatal("terminal order must not regress to open")
	}
	if _, err := TransitionOrder(OrderPartiallyFilled, OrderUnknown); err == nil {
		t.Fatal("known partial fill must not regress to unknown")
	}
	partial, _ := NewQuantity(decimal.RequireFromString("0.4"))
	full, _ := NewQuantity(decimal.RequireFromString("0.7"))
	current := OrderReport{State: OrderPartiallyFilled, FilledQuantity: partial}
	next := OrderReport{State: OrderFilled, FilledQuantity: full}
	merged, err := ApplyOrderReport(current, next)
	if err != nil || merged.State != OrderFilled || merged.FilledQuantity.String() != "0.7" {
		t.Fatalf("partial -> full = %#v, %v", merged, err)
	}
	regressed := OrderReport{State: OrderPartiallyFilled, FilledQuantity: partial}
	if _, err := ApplyOrderReport(OrderReport{State: OrderFilled, FilledQuantity: full}, regressed); err == nil {
		t.Fatal("expected terminal filled order to reject regression")
	}
	shrunk := OrderReport{State: OrderPartiallyFilled, FilledQuantity: ZeroQuantity()}
	if _, err := ApplyOrderReport(current, shrunk); err == nil {
		t.Fatal("expected cumulative filled quantity shrink to be rejected")
	}
}
