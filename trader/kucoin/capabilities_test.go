package kucoin

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	tradingdomain "nofx/domain/trading"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type kucoinFixtureTransport func(*http.Request) (*http.Response, error)

func (f kucoinFixtureTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func kucoinFixtureResponse(data any) *http.Response {
	raw, _ := json.Marshal(map[string]any{"code": "200000", "data": data})
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(raw)))}
}

func newKuCoinFixture(t *testing.T, handler func(*http.Request) (*http.Response, error)) *KuCoinTrader {
	t.Helper()
	return &KuCoinTrader{
		apiKey: "key", secretKey: "secret", passphrase: "pass",
		httpClient:         &http.Client{Transport: kucoinFixtureTransport(handler)},
		cacheDuration:      time.Hour,
		contractsCache:     map[string]*KuCoinContract{"XBTUSDTM": {Symbol: "XBTUSDTM", Multiplier: 0.001, TickSize: 0.1, QuoteCurrency: "USDT"}},
		contractsCacheTime: time.Now(),
	}
}

func TestKuCoinContractSettingsUseOfficialSwitchAndLeverageEndpoints(t *testing.T) {
	var calls []string
	venue := newKuCoinFixture(t, func(request *http.Request) (*http.Response, error) {
		calls = append(calls, request.Method+" "+request.URL.Path)
		body, _ := io.ReadAll(request.Body)
		switch request.URL.Path {
		case kucoinMarginModePath:
			var payload map[string]string
			require.NoError(t, json.Unmarshal(body, &payload))
			require.Equal(t, map[string]string{"symbol": "XBTUSDTM", "marginMode": "ISOLATED"}, payload)
		case kucoinLeveragePath:
			var payload map[string]string
			require.NoError(t, json.Unmarshal(body, &payload))
			require.Equal(t, map[string]string{"symbol": "XBTUSDTM", "leverage": "5"}, payload)
		default:
			t.Fatalf("unexpected request %s %s", request.Method, request.URL.Path)
		}
		return kucoinFixtureResponse(map[string]any{}), nil
	})
	instrument := tradingdomain.InstrumentID{Venue: "kucoin", Symbol: "BTCUSDT"}
	err := venue.ApplyContractSettings(t.Context(), instrument, tradingdomain.ContractSettings{Leverage: 5, MarginMode: tradingdomain.MarginIsolated})
	require.NoError(t, err)
	require.Equal(t, []string{"POST " + kucoinMarginModePath, "POST " + kucoinLeveragePath}, calls)
	require.Equal(t, tradingdomain.MarginIsolated, venue.configuredMarginMode(instrument.Symbol))
}

func TestKuCoinLimitOrderCarriesPriceTimeInForceAndConfiguredMarginMode(t *testing.T) {
	venue := newKuCoinFixture(t, func(request *http.Request) (*http.Response, error) {
		switch request.Method + " " + request.URL.Path {
		case "DELETE " + kucoinCancelOrderPath, "DELETE " + kucoinCancelStopPath:
			return kucoinFixtureResponse(map[string]any{}), nil
		case "POST " + kucoinLeveragePath:
			return kucoinFixtureResponse(map[string]any{}), nil
		case "POST " + kucoinOrderPath:
			body, _ := io.ReadAll(request.Body)
			var payload map[string]any
			require.NoError(t, json.Unmarshal(body, &payload))
			require.Equal(t, "limit", payload["type"])
			require.Equal(t, "50001.2", payload["price"])
			require.Equal(t, "GTC", payload["timeInForce"])
			require.Equal(t, true, payload["postOnly"])
			require.Equal(t, "ISOLATED", payload["marginMode"])
			require.Equal(t, "5", payload["leverage"])
			require.Equal(t, float64(125), payload["size"])
			return kucoinFixtureResponse(map[string]any{"orderId": "order-1"}), nil
		case "GET " + kucoinOrderPath + "/order-1":
			return kucoinFixtureResponse(map[string]any{"id": "order-1", "symbol": "XBTUSDTM", "status": "open", "size": 125, "dealSize": 0, "side": "buy", "price": "50001.2"}), nil
		default:
			t.Fatalf("unexpected request %s %s", request.Method, request.URL.Path)
			return nil, nil
		}
	})
	venue.rememberConfiguredMarginMode("BTCUSDT", tradingdomain.MarginIsolated)
	key, _ := tradingdomain.NewIdempotencyKey("limit-kucoin-1")
	quantity, _ := tradingdomain.NewQuantity(decimal.RequireFromString("0.125"))
	price, _ := tradingdomain.NewPrice(decimal.RequireFromString("50001.23"))
	intent := tradingdomain.OrderIntent{
		ClientOrderID: key, Instrument: tradingdomain.InstrumentID{Venue: "kucoin", Symbol: "BTCUSDT"},
		Effect: tradingdomain.EffectOpen, PositionSide: tradingdomain.PositionLong, Side: tradingdomain.OrderBuy,
		Type: tradingdomain.OrderTypeLimit, TimeInForce: tradingdomain.TimeInForceGTC, Quantity: quantity, Price: price, Leverage: 5, PostOnly: true,
	}
	report, err := venue.SubmitOrder(t.Context(), intent)
	require.NoError(t, err)
	require.Equal(t, "order-1", report.VenueOrderID)
	require.Equal(t, tradingdomain.OrderOpen, report.State)
	require.Equal(t, "0.125", report.RequestedQuantity.String())
}

func TestKuCoinOrderBookUsesOfficialDepthEndpoint(t *testing.T) {
	venue := newKuCoinFixture(t, func(request *http.Request) (*http.Response, error) {
		require.Equal(t, http.MethodGet, request.Method)
		require.Equal(t, "/api/v1/level2/depth20", request.URL.Path)
		require.Equal(t, "XBTUSDTM", request.URL.Query().Get("symbol"))
		return kucoinFixtureResponse(map[string]any{"symbol": "XBTUSDTM", "sequence": 1, "bids": [][]any{{50000, 200}}, "asks": [][]any{{50001, 300}}}), nil
	})
	book, err := venue.OrderBook(t.Context(), tradingdomain.InstrumentID{Venue: "kucoin", Symbol: "BTCUSDT"}, 10)
	require.NoError(t, err)
	require.Equal(t, "50000", book.Bids[0].Price.String())
	require.Equal(t, "0.2", book.Bids[0].Quantity.String())
	require.Equal(t, "0.3", book.Asks[0].Quantity.String())
}
