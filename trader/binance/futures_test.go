package binance

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tradingdomain "nofx/domain/trading"

	"github.com/adshao/go-binance/v2/futures"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type binanceTestTransport func(*http.Request) (*http.Response, error)

func (f binanceTestTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func binanceJSONResponse(value any) *http.Response {
	payload, _ := json.Marshal(value)
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(string(payload))),
	}
}

func newTypedBinanceTestTrader(t *testing.T, cancelAllCalls *atomic.Int32) *FuturesTrader {
	t.Helper()
	transport := binanceTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodDelete && r.URL.Path == "/fapi/v1/allOpenOrders" && cancelAllCalls != nil {
			cancelAllCalls.Add(1)
		}
		var response any
		switch r.URL.Path {
		case "/fapi/v2/account":
			response = map[string]any{
				"totalWalletBalance":    "10000.00",
				"availableBalance":      "8000.00",
				"totalUnrealizedProfit": "100.50",
				"totalMarginBalance":    "10100.50",
				"totalInitialMargin":    "2000.00",
			}
		case "/fapi/v2/positionRisk":
			response = []map[string]any{{
				"symbol": "BTCUSDT", "positionAmt": "0.5", "entryPrice": "50000.00",
				"markPrice": "50500.00", "unRealizedProfit": "250.00",
				"liquidationPrice": "45000.00", "leverage": "10", "positionSide": "LONG",
			}}
		case "/fapi/v1/ticker/price", "/fapi/v2/ticker/price":
			symbol := r.URL.Query().Get("symbol")
			if symbol == "" {
				symbol = "BTCUSDT"
			}
			response = []map[string]any{{"symbol": symbol, "price": "50000.00"}}
		case "/fapi/v1/exchangeInfo":
			response = map[string]any{"symbols": []map[string]any{{
				"symbol": "BTCUSDT", "pricePrecision": 2, "quantityPrecision": 3,
				"filters": []map[string]any{
					{"filterType": "PRICE_FILTER", "tickSize": "0.01"},
					{"filterType": "LOT_SIZE", "stepSize": "0.001"},
				},
			}}}
		case "/fapi/v1/depth":
			response = map[string]any{
				"lastUpdateId": 1,
				"bids":         [][]string{{"50000", "1.5"}, {"49999", "2.0"}},
				"asks":         [][]string{{"50001", "1.0"}},
			}
		case "/fapi/v1/order":
			if r.Method == http.MethodPost {
				_ = r.ParseForm()
				quantity := r.Form.Get("quantity")
				if quantity == "" {
					quantity = "0.1"
				}
				price := r.Form.Get("price")
				if price == "" {
					price = "50000"
				}
				response = map[string]any{
					"orderId": 123456, "symbol": "BTCUSDT", "status": "FILLED",
					"clientOrderId": r.Form.Get("newClientOrderId"),
					"price":         price, "avgPrice": price, "origQty": quantity, "executedQty": quantity,
					"timeInForce": r.Form.Get("timeInForce"), "type": r.Form.Get("type"),
					"side": r.Form.Get("side"), "positionSide": r.Form.Get("positionSide"),
				}
			} else {
				response = map[string]any{"orderId": 123456, "symbol": "BTCUSDT", "status": "FILLED"}
			}
		case "/fapi/v1/allOpenOrders":
			response = map[string]any{"code": 200, "msg": "ok"}
		case "/fapi/v1/algoOrder":
			_ = r.ParseForm()
			response = map[string]any{
				"algoId": 777, "clientAlgoId": r.Form.Get("clientAlgoId"),
				"symbol": "BTCUSDT", "side": r.Form.Get("side"), "positionSide": r.Form.Get("positionSide"),
				"orderType": r.Form.Get("type"), "triggerPrice": r.Form.Get("triggerPrice"),
				"quantity": "0", "algoStatus": "NEW",
			}
		case "/fapi/v1/openOrders", "/fapi/v1/openAlgoOrders":
			response = []map[string]any{}
		case "/fapi/v1/algoOpenOrders":
			response = map[string]any{"code": 200, "msg": "ok"}
		default:
			response = map[string]any{}
		}
		return binanceJSONResponse(response), nil
	})
	client := futures.NewClient("test_api_key", "test_secret_key")
	client.HTTPClient = &http.Client{Transport: transport}
	return &FuturesTrader{client: client, cacheDuration: time.Minute}
}

func TestFuturesTrader_InterfaceCompliance(t *testing.T) {
	var _ tradingdomain.DerivativeVenue = (*FuturesTrader)(nil)
}

func TestBinanceTypedVenueContract(t *testing.T) {
	trader := newTypedBinanceTestTrader(t, nil)
	ctx := context.Background()
	instrument, err := tradingdomain.NewInstrumentID("binance", "BTCUSDT")
	require.NoError(t, err)

	account, err := trader.AccountSnapshot(ctx)
	require.NoError(t, err)
	require.Equal(t, "10100.5", account.TotalEquity.Amount().String())
	require.Equal(t, "10000", account.WalletBalance.Amount().String())
	require.Equal(t, "8000", account.AvailableBalance.Amount().String())
	require.Equal(t, "100.5", account.UnrealizedPnL.Amount().String())
	require.Equal(t, "2000", account.MarginUsed.Amount().String())

	positions, err := trader.Positions(ctx)
	require.NoError(t, err)
	require.Len(t, positions, 1)
	require.Equal(t, tradingdomain.PositionLong, positions[0].Side)
	require.Equal(t, "0.5", positions[0].Quantity.String())

	price, err := trader.MarketPrice(ctx, instrument)
	require.NoError(t, err)
	require.Equal(t, "50000", price.String())

	qty, err := tradingdomain.NewQuantity(decimal.RequireFromString("0.12345"))
	require.NoError(t, err)
	formatted, err := trader.FormatQuantity(ctx, instrument, qty)
	require.NoError(t, err)
	require.Equal(t, "0.123", formatted.Value.String())
	require.Equal(t, "0.123", strings.TrimRight(strings.TrimRight(formatted.Text, "0"), "."))

	book, err := trader.OrderBook(ctx, instrument, 5)
	require.NoError(t, err)
	require.Len(t, book.Bids, 2)
	require.Len(t, book.Asks, 1)
	require.Equal(t, "50000", book.Bids[0].Price.String())
	require.Equal(t, "1.5", book.Bids[0].Quantity.String())

	protectionQty, err := tradingdomain.NewQuantity(decimal.RequireFromString("0.1"))
	require.NoError(t, err)
	trigger, err := tradingdomain.NewPrice(decimal.RequireFromString("49000"))
	require.NoError(t, err)
	protection, err := tradingdomain.NewProtectionIntent("binance", "BTCUSDT", "sl-1", tradingdomain.PositionLong, tradingdomain.ProtectionStopLoss, protectionQty, trigger)
	require.NoError(t, err)
	report, err := trader.SubmitProtection(ctx, protection)
	require.NoError(t, err)
	require.Equal(t, tradingdomain.OrderOpen, report.State)
	require.Equal(t, "777", report.VenueOrderID)
	require.Equal(t, "49000", trigger.String())
}

func TestCalculatePositionSize(t *testing.T) {
	trader := &FuturesTrader{}
	quantity := trader.CalculatePositionSize(10000, 2, 50000, 10)
	require.InDelta(t, 0.04, quantity, 0.0001)
}

func TestGetBrOrderID(t *testing.T) {
	ids := make(map[string]bool)
	for range 3 {
		id := getBrOrderID()
		require.True(t, strings.HasPrefix(id, "x-KzrpZaP9"))
		require.LessOrEqual(t, len(id), 32)
		require.False(t, ids[id])
		ids[id] = true
	}
}

func TestBinanceCloseKeepsOtherOrdersAndReportsFill(t *testing.T) {
	var cancelAllCalls atomic.Int32
	trader := newTypedBinanceTestTrader(t, &cancelAllCalls)
	quantity, err := tradingdomain.NewQuantity(decimal.RequireFromString("0.1"))
	require.NoError(t, err)
	intent, err := tradingdomain.NewMarketCloseIntent("binance", "BTCUSDT", "close-1", tradingdomain.PositionLong, quantity)
	require.NoError(t, err)
	result, err := trader.SubmitOrder(context.Background(), intent)
	require.NoError(t, err)
	require.Equal(t, tradingdomain.OrderFilled, result.State)
	require.Equal(t, "0.1", result.FilledQuantity.String())
	require.Equal(t, int32(0), cancelAllCalls.Load())
}
