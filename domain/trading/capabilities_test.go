package trading

import (
	"errors"
	"testing"

	"github.com/shopspring/decimal"
)

func TestCapabilityErrorsSeparateSupportFromAvailability(t *testing.T) {
	cause := errors.New("transport interrupted")
	unsupported := UnsupportedCapability("gate", CapabilityContractSettings, "margin mode is venue managed")
	if !errors.Is(unsupported, ErrUnsupportedCapability) || errors.Is(unsupported, ErrCapabilityUnavailable) || errors.Is(unsupported, cause) {
		t.Fatalf("unsupported classification failed: %v", unsupported)
	}
	unavailable := CapabilityUnavailable("binance", CapabilityOpenMarginReview, "fresh snapshot failed", cause)
	if !errors.Is(unavailable, ErrCapabilityUnavailable) || !errors.Is(unavailable, cause) || errors.Is(unavailable, ErrUnsupportedCapability) {
		t.Fatalf("unavailable classification failed: %v", unavailable)
	}
	joined := errors.Join(unsupported, cause)
	if !errors.Is(joined, ErrUnsupportedCapability) || !errors.Is(joined, cause) {
		t.Fatalf("joined errors lost capability classification: %v", joined)
	}
}

func TestOrderReferenceAndProtectionCancelTranslation(t *testing.T) {
	instrument, _ := NewInstrumentID("okx", "BTC-USDT-SWAP")
	if _, err := NewVenueOrderReference(" "); err == nil {
		t.Fatal("blank venue order ID accepted")
	}
	if _, err := NewClientIndexReference(0); err == nil {
		t.Fatal("zero client index accepted")
	}
	if err := (OrderReference{}).Validate(); err == nil {
		t.Fatal("empty order reference accepted")
	}
	clientRef, err := NewClientOrderReference("manual-42")
	if err != nil || clientRef.ClientOrderID != "manual-42" {
		t.Fatalf("client order reference = %+v, %v", clientRef, err)
	}
	if err := clientRef.Validate(); err != nil {
		t.Fatal(err)
	}
	venueRef, _ := NewVenueOrderReference(" 42 ")
	if err := venueRef.Validate(); err != nil || venueRef.VenueOrderID != "42" {
		t.Fatalf("venue reference = %+v, %v", venueRef, err)
	}
	indexRef, _ := NewClientIndexReference(9)
	if err := indexRef.Validate(); err != nil {
		t.Fatal(err)
	}
	fromReport := OrderReferenceFromReport(OrderReport{ClientOrderIndex: 17})
	if err := fromReport.Validate(); err != nil || fromReport.ClientOrderIndex != 17 {
		t.Fatalf("report reference = %+v, %v", fromReport, err)
	}
	for kind, want := range map[ProtectionKind]CancelScope{"": CancelAllProtection, ProtectionStopLoss: CancelStopLoss, ProtectionTakeProfit: CancelTakeProfit} {
		req, err := NewProtectionCancelRequest(instrument, kind)
		if err != nil {
			t.Fatal(err)
		}
		if got := req.CancelOrderRequest().Scope; got != want {
			t.Fatalf("kind %q -> %q, want %q", kind, got, want)
		}
	}
	if _, err := NewProtectionCancelRequest(InstrumentID{}, ""); err == nil {
		t.Fatal("missing protection instrument accepted")
	}
	if _, err := NewProtectionCancelRequest(instrument, ProtectionKind("invalid")); err == nil {
		t.Fatal("invalid protection kind accepted")
	}
}

func TestContractSettingsAndOpenMarginContracts(t *testing.T) {
	for _, invalid := range []ContractSettings{{}, {Leverage: -1}, {MarginMode: MarginMode("invalid")}} {
		if err := invalid.Validate(); err == nil {
			t.Fatalf("invalid settings accepted: %+v", invalid)
		}
	}
	valid := []ContractSettings{{Leverage: 5}, {MarginMode: MarginIsolated}, {Leverage: 3, MarginMode: MarginCross}}
	for _, settings := range valid {
		if err := settings.Validate(); err != nil {
			t.Fatalf("valid settings rejected: %+v: %v", settings, err)
		}
	}
	usdt := func(v string) Money { return NewMoney(decimal.RequireFromString(v), "USDT") }
	snapshot := AccountSnapshot{TotalEquity: usdt("100"), MarginUsed: usdt("80"), AvailableBalance: usdt("20"), MarginUsedKnown: true}
	basis, err := NewOpenMarginBasis(snapshot)
	if err != nil || !basis.TotalEquity.Amount().Equal(snapshot.TotalEquity.Amount()) {
		t.Fatalf("valid margin basis: %+v, %v", basis, err)
	}
	for _, invalid := range []AccountSnapshot{
		{TotalEquity: usdt("100"), MarginUsed: usdt("80")},
		{TotalEquity: usdt("0"), MarginUsed: usdt("0"), MarginUsedKnown: true},
		{TotalEquity: usdt("100"), MarginUsed: NewMoney(decimal.NewFromInt(80), "USDC"), MarginUsedKnown: true},
		{TotalEquity: usdt("100"), MarginUsed: usdt("-1"), MarginUsedKnown: true},
	} {
		if _, err := NewOpenMarginBasis(invalid); !errors.Is(err, ErrCapabilityUnavailable) {
			t.Fatalf("invalid basis accepted: %+v, %v", invalid, err)
		}
	}
}

func TestOrderCapabilityMatrixValidation(t *testing.T) {
	caps := OrderCapabilities{
		OrderTypes: []OrderType{OrderTypeMarket, OrderTypeLimit},
		Effects:    []OrderEffect{EffectOpen, EffectClose},
	}
	open := OrderIntent{Instrument: InstrumentID{Venue: "test", Symbol: "BTC"}, Type: OrderTypeMarket, Effect: EffectOpen}
	if err := caps.Validate(open); err != nil {
		t.Fatalf("supported order rejected: %v", err)
	}
	limit := open
	limit.Type = OrderTypeLimit
	marketOnly := OrderCapabilities{OrderTypes: []OrderType{OrderTypeMarket}, Effects: caps.Effects}
	err := marketOnly.Validate(limit)
	if !errors.Is(err, ErrUnsupportedCapability) {
		t.Fatalf("unsupported order type error = %v", err)
	}
	spot := open
	spot.Effect = EffectSpot
	if err := caps.Validate(spot); !errors.Is(err, ErrUnsupportedCapability) {
		t.Fatalf("unsupported effect error = %v", err)
	}
}

func TestSpotMarketIntentAmountSemantics(t *testing.T) {
	quantity, _ := NewQuantity(decimal.RequireFromString("0.25"))
	sell, err := NewSpotMarketSellIntent("indodax", "BTCIDR", "sell-1", quantity)
	if err != nil || sell.Side != OrderSell || sell.Type != OrderTypeMarket || sell.Quantity.String() != "0.25" {
		t.Fatalf("sell intent = %+v, %v", sell, err)
	}
	amount := NewMoney(decimal.RequireFromString("100000"), "IDR")
	buy, err := NewSpotMarketBuyIntent("indodax", "BTCIDR", "buy-1", amount)
	if err != nil || buy.Side != OrderBuy || buy.Type != OrderTypeMarket || buy.Quantity.Decimal().Sign() != 0 || !buy.QuoteAmount.Amount().Equal(amount.Amount()) {
		t.Fatalf("buy intent = %+v, %v", buy, err)
	}
	if _, err := NewSpotMarketBuyIntent("indodax", "BTCIDR", "buy-2", Money{}); err == nil {
		t.Fatal("empty quote amount accepted")
	}
	if _, err := NewSpotMarketSellIntent("indodax", "BTCIDR", "sell-2", ZeroQuantity()); err == nil {
		t.Fatal("zero sell quantity accepted")
	}
}
