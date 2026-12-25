package lighter

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	tradingdomain "nofx/domain/trading"

	"github.com/shopspring/decimal"
)

// 测试配置 —— 出于安全考虑使用环境变量
// 运行方式：
//   LIGHTER_TEST=1 LIGHTER_WALLET=0x... LIGHTER_API_KEY=... LIGHTER_API_KEY_INDEX=2 go test -v ./trader/lighter

func getTestConfig() (walletAddr, apiKey string, apiKeyIndex int) {
	walletAddr = os.Getenv("LIGHTER_WALLET")
	apiKey = os.Getenv("LIGHTER_API_KEY")
	apiKeyIndex = 2
	if idx := os.Getenv("LIGHTER_API_KEY_INDEX"); idx != "" {
		fmt.Sscanf(idx, "%d", &apiKeyIndex)
	}
	return
}

func skipIfNoEnv(t *testing.T) {
	t.Helper()
	if os.Getenv("LIGHTER_TEST") != "1" {
		t.Skip("Skipping Lighter integration test. Set LIGHTER_TEST=1 to run")
	}
	if os.Getenv("LIGHTER_WALLET") == "" || os.Getenv("LIGHTER_API_KEY") == "" {
		t.Skip("Skipping: LIGHTER_WALLET and LIGHTER_API_KEY are required")
	}
}

func skipIfJurisdictionRestricted(t *testing.T, err error) {
	t.Helper()
	if err != nil && strings.Contains(err.Error(), "restricted jurisdiction") {
		t.Skip("Skipping: API blocked due to geographic restriction")
	}
}

func createTestTrader(t *testing.T) *LighterTraderV2 {
	t.Helper()
	walletAddr, apiKey, apiKeyIndex := getTestConfig()
	trader, err := NewLighterTraderV2(walletAddr, apiKey, apiKeyIndex, false)
	skipIfJurisdictionRestricted(t, err)
	if err != nil {
		t.Fatalf("Failed to create trader: %v", err)
	}
	return trader
}

func TestLighterAccountInit(t *testing.T) {
	skipIfNoEnv(t)
	trader := createTestTrader(t)
	defer trader.Cleanup()
	if trader.accountIndex <= 0 {
		t.Errorf("expected valid account index, got %d", trader.accountIndex)
	}
}

func TestLighterAPIKeyVerification(t *testing.T) {
	skipIfNoEnv(t)
	trader := createTestTrader(t)
	defer trader.Cleanup()
	if err := trader.checkClient(); err != nil {
		t.Fatalf("API key verification failed: %v", err)
	}
}

func TestLighterGetBalance(t *testing.T) {
	skipIfNoEnv(t)
	trader := createTestTrader(t)
	defer trader.Cleanup()
	account, err := trader.AccountSnapshot(context.Background())
	skipIfJurisdictionRestricted(t, err)
	if err != nil {
		t.Fatalf("AccountSnapshot failed: %v", err)
	}
	t.Logf("总净值=%s 可用=%s 已用保证金=%s 未实现盈亏=%s",
		account.TotalEquity, account.AvailableBalance, account.MarginUsed, account.UnrealizedPnL)
}

func TestLighterGetPositions(t *testing.T) {
	skipIfNoEnv(t)
	trader := createTestTrader(t)
	defer trader.Cleanup()
	positions, err := trader.Positions(context.Background())
	skipIfJurisdictionRestricted(t, err)
	if err != nil {
		t.Fatalf("Positions failed: %v", err)
	}
	for _, pos := range positions {
		t.Logf("%s %s qty=%s entry=%s mark=%s",
			pos.Instrument.Symbol, pos.Side, pos.Quantity, pos.EntryPrice, pos.MarkPrice)
	}
}

func TestLighterMarketPrice(t *testing.T) {
	skipIfNoEnv(t)
	trader := createTestTrader(t)
	defer trader.Cleanup()
	instrument, _ := tradingdomain.NewInstrumentID("lighter", "ETH")
	price, err := trader.MarketPrice(context.Background(), instrument)
	skipIfJurisdictionRestricted(t, err)
	if err != nil {
		t.Fatalf("MarketPrice failed: %v", err)
	}
	if !price.IsPositive() {
		t.Fatalf("invalid price: %s", price)
	}
}

func TestLighterGetOrderBook(t *testing.T) {
	skipIfNoEnv(t)
	trader := createTestTrader(t)
	defer trader.Cleanup()
	instrument, _ := tradingdomain.NewInstrumentID("lighter", "ETH")
	book, err := trader.OrderBook(context.Background(), instrument, 10)
	skipIfJurisdictionRestricted(t, err)
	if err != nil {
		t.Fatalf("OrderBook failed: %v", err)
	}
	if len(book.Bids) == 0 || len(book.Asks) == 0 {
		t.Fatalf("expected non-empty order book")
	}
}

func TestLighterTradesAndClosedPnL(t *testing.T) {
	skipIfNoEnv(t)
	trader := createTestTrader(t)
	defer trader.Cleanup()
	start := time.Now().Add(-24 * time.Hour)
	trades, err := trader.GetTradesContext(context.Background(), start, 100)
	skipIfJurisdictionRestricted(t, err)
	if err != nil {
		t.Fatalf("GetTrades failed: %v", err)
	}
	t.Logf("trades=%d", len(trades))
	records, err := trader.ClosedPnL(context.Background(), tradingdomain.ClosedPnLQuery{Since: start, Limit: 100})
	if err != nil {
		t.Fatalf("ClosedPnL failed: %v", err)
	}
	t.Logf("closed pnl records=%d", len(records))
}

func TestLighterLimitOrderLifecycle(t *testing.T) {
	skipIfNoEnv(t)
	if os.Getenv("LIGHTER_TRADE_TEST") != "1" {
		t.Skip("Skipping live trading test. Set LIGHTER_TRADE_TEST=1 to run")
	}
	trader := createTestTrader(t)
	defer trader.Cleanup()
	ctx := context.Background()
	instrument, _ := tradingdomain.NewInstrumentID("lighter", "ETH")
	price, err := trader.MarketPrice(ctx, instrument)
	skipIfJurisdictionRestricted(t, err)
	if err != nil {
		t.Fatalf("MarketPrice failed: %v", err)
	}
	limitPrice, _ := tradingdomain.NewPrice(price.Decimal().Mul(decimal.RequireFromString("0.5")))
	quantity, _ := tradingdomain.NewQuantity(decimal.RequireFromString("0.01"))
	key, _ := tradingdomain.NewIdempotencyKey(fmt.Sprintf("itest-%d", time.Now().UnixNano()%1_000_000_000))
	intent := tradingdomain.OrderIntent{
		ClientOrderID: key, Instrument: instrument, Effect: tradingdomain.EffectOpen,
		PositionSide: tradingdomain.PositionLong, Side: tradingdomain.OrderBuy,
		Type: tradingdomain.OrderTypeLimit, TimeInForce: tradingdomain.TimeInForceGTC,
		Quantity: quantity, Price: limitPrice,
	}
	report, err := trader.SubmitOrder(ctx, intent)
	if err != nil {
		if report.HasVenueReference() {
			_ = trader.CancelOrders(ctx, tradingdomain.CancelOrderRequest{
				Scope: tradingdomain.CancelSingle, Instrument: instrument, OrderID: report.VenueOrderID,
			})
		}
		t.Fatalf("SubmitOrder failed: %v", err)
	}
	if report.State != tradingdomain.OrderOpen {
		t.Fatalf("expected open limit order, got %s", report.State)
	}
	if err := trader.CancelOrders(ctx, tradingdomain.CancelOrderRequest{
		Scope: tradingdomain.CancelSingle, Instrument: instrument, OrderID: report.VenueOrderID,
	}); err != nil {
		t.Fatalf("CancelOrders failed: %v", err)
	}
}
