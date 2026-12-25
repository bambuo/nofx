package indodax

import (
	"context"
	"os"
	"testing"
	"time"

	tradingdomain "nofx/domain/trading"

	"github.com/shopspring/decimal"
)

func getIndodaxTestCredentials(t *testing.T) (string, string) {
	t.Helper()
	apiKey := os.Getenv("INDODAX_TEST_API_KEY")
	secretKey := os.Getenv("INDODAX_TEST_SECRET_KEY")
	if apiKey == "" || secretKey == "" {
		t.Skip("Indodax test credentials not set (INDODAX_TEST_API_KEY, INDODAX_TEST_SECRET_KEY)")
	}
	return apiKey, secretKey
}

func createIndodaxTestTrader(t *testing.T) *IndodaxTrader {
	t.Helper()
	apiKey, secretKey := getIndodaxTestCredentials(t)
	return NewIndodaxTrader(apiKey, secretKey)
}

func TestIndodaxTrader_InterfaceCompliance(t *testing.T) {
	var _ tradingdomain.ExecutionVenue = (*IndodaxTrader)(nil)
}

func TestNewIndodaxTrader(t *testing.T) {
	trader := NewIndodaxTrader("test_api_key", "test_secret_key")
	if trader == nil {
		t.Fatal("expected non-nil trader")
	}
	if trader.apiKey != "test_api_key" || trader.secretKey != "test_secret_key" {
		t.Fatal("credentials not stored")
	}
	if trader.httpClient == nil {
		t.Fatal("expected non-nil httpClient")
	}
}

func TestIndodaxTrader_SymbolConversion(t *testing.T) {
	trader := NewIndodaxTrader("test", "test")
	for input, want := range map[string]string{
		"BTCIDR": "btc_idr", "ETHIDR": "eth_idr", "SOLIDR": "sol_idr",
		"btc_idr": "btc_idr", "ETHBTC": "eth_btc",
	} {
		if got := trader.convertSymbol(input); got != want {
			t.Errorf("convertSymbol(%s) = %s, want %s", input, got, want)
		}
	}
	for input, want := range map[string]string{"btc_idr": "BTCIDR", "eth_idr": "ETHIDR", "BTCIDR": "BTCIDR"} {
		if got := trader.convertSymbolBack(input); got != want {
			t.Errorf("convertSymbolBack(%s) = %s, want %s", input, got, want)
		}
	}
}

func TestIndodaxTrader_GetCoinFromSymbol(t *testing.T) {
	trader := NewIndodaxTrader("test", "test")
	for input, want := range map[string]string{
		"BTCIDR": "btc", "ETHIDR": "eth", "btc_idr": "btc", "eth_idr": "eth",
	} {
		if got := trader.getCoinFromSymbol(input); got != want {
			t.Errorf("getCoinFromSymbol(%s) = %s, want %s", input, got, want)
		}
	}
}

func TestIndodaxTrader_SignAndNonce(t *testing.T) {
	trader := NewIndodaxTrader("api_key", "secret_key")
	sig := trader.sign("method=getInfo&nonce=1000")
	if len(sig) != 128 {
		t.Fatalf("expected 128-char signature, got %d", len(sig))
	}
	if sig != trader.sign("method=getInfo&nonce=1000") {
		t.Fatal("signature should be deterministic")
	}
	n1, n2 := trader.getNonce(), trader.getNonce()
	if n2 <= n1 {
		t.Fatalf("nonce should increase: %d <= %d", n2, n1)
	}
}

func TestIndodaxTrader_SpotOnlyRestrictions(t *testing.T) {
	trader := NewIndodaxTrader("test", "test")
	instrument, _ := tradingdomain.NewInstrumentID("indodax", "BTCIDR")
	ctx := context.Background()
	qty, _ := tradingdomain.NewQuantity(decimal.RequireFromString("0.001"))
	shortIntent, err := tradingdomain.NewMarketOpenIntent("indodax", "BTCIDR", "short-1", tradingdomain.PositionShort, qty, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := trader.SubmitOrder(ctx, shortIntent); err == nil {
		t.Error("short open should fail on spot exchange")
	}
	closeShort, _ := tradingdomain.NewMarketCloseIntent("indodax", "BTCIDR", "close-short-1", tradingdomain.PositionShort, qty)
	if _, err := trader.SubmitOrder(ctx, closeShort); err == nil {
		t.Error("short close should fail on spot exchange")
	}
	if err := trader.SetLeverage(ctx, instrument, 10); err != nil {
		t.Errorf("SetLeverage should be no-op: %v", err)
	}
	if err := trader.SetMarginMode(ctx, instrument, tradingdomain.MarginCross); err != nil {
		t.Errorf("SetMarginMode should be no-op: %v", err)
	}
}

func TestIndodaxTrader_ParseFloat(t *testing.T) {
	for input, want := range map[any]float64{123.45: 123.45, "123.45": 123.45, 123: 123, int64(123): 123, nil: 0, "0": 0, "": 0} {
		if got := parseFloat(input); got != want {
			t.Errorf("parseFloat(%v) = %f, want %f", input, got, want)
		}
	}
}

func TestIndodaxConnection(t *testing.T) {
	trader := createIndodaxTestTrader(t)
	account, err := trader.AccountSnapshot(context.Background())
	if err != nil {
		t.Fatalf("AccountSnapshot failed: %v", err)
	}
	t.Logf("balance: %s", account.TotalEquity)
}

func TestIndodaxGetPositions(t *testing.T) {
	trader := createIndodaxTestTrader(t)
	positions, err := trader.Positions(context.Background())
	if err != nil {
		t.Fatalf("Positions failed: %v", err)
	}
	for _, pos := range positions {
		t.Logf("%s qty=%s mark=%s", pos.Instrument.Symbol, pos.Quantity, pos.MarkPrice)
	}
}

func TestIndodaxGetMarketPrice(t *testing.T) {
	trader := createIndodaxTestTrader(t)
	for _, pair := range []string{"BTCIDR", "ETHIDR"} {
		instrument, _ := tradingdomain.NewInstrumentID("indodax", pair)
		price, err := trader.MarketPrice(context.Background(), instrument)
		if err != nil {
			t.Errorf("MarketPrice(%s) failed: %v", pair, err)
			continue
		}
		t.Logf("%s=%s", pair, price)
	}
}

func TestIndodaxGetOpenOrders(t *testing.T) {
	trader := createIndodaxTestTrader(t)
	instrument, _ := tradingdomain.NewInstrumentID("indodax", "BTCIDR")
	orders, err := trader.OpenOrders(context.Background(), instrument)
	if err != nil {
		t.Fatalf("OpenOrders failed: %v", err)
	}
	t.Logf("open orders=%d", len(orders))
}

func TestIndodaxGetClosedPnL(t *testing.T) {
	trader := createIndodaxTestTrader(t)
	records, err := trader.ClosedPnL(context.Background(), tradingdomain.ClosedPnLQuery{Since: time.Now().Add(-7 * 24 * time.Hour), Limit: 10})
	if err != nil {
		t.Fatalf("ClosedPnL failed: %v", err)
	}
	t.Logf("closed pnl records=%d", len(records))
}

func TestIndodaxLoadPairs(t *testing.T) {
	trader := createIndodaxTestTrader(t)
	if err := trader.loadPairs(); err != nil {
		t.Fatalf("loadPairs failed: %v", err)
	}
	trader.pairCacheMutex.RLock()
	defer trader.pairCacheMutex.RUnlock()
	if len(trader.pairCache) == 0 {
		t.Fatal("expected loaded pairs")
	}
}
