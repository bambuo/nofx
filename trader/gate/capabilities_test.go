package gate

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	tradingdomain "nofx/domain/trading"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func gateCapabilityFixture(t *testing.T, handler func(*http.Request) (*http.Response, error)) *GateTrader {
	t.Helper()
	venue := NewGateTrader("key", "secret")
	venue.client.GetConfig().HTTPClient = &http.Client{Transport: gateTestTransport(func(request *http.Request) (*http.Response, error) {
		if strings.HasSuffix(request.URL.Path, "/futures/usdt/contracts/BTC_USDT") {
			return gateJSONResponse(map[string]any{"name": "BTC_USDT", "quanto_multiplier": "0.001", "order_price_round": "0.1"}), nil
		}
		return handler(request)
	})}
	return venue
}

func TestGateLimitOrderUsesOfficialPriceAndTimeInForce(t *testing.T) {
	venue := gateCapabilityFixture(t, func(request *http.Request) (*http.Response, error) {
		require.Equal(t, http.MethodPost, request.Method)
		require.True(t, strings.HasSuffix(request.URL.Path, "/futures/usdt/orders"), request.URL.Path)
		body, err := io.ReadAll(request.Body)
		require.NoError(t, err)
		var order map[string]any
		require.NoError(t, json.Unmarshal(body, &order))
		require.Equal(t, "50001.2", order["price"])
		require.Equal(t, "gtc", order["tif"])
		require.Equal(t, float64(125), order["size"])
		require.Equal(t, "t-limit-gate-1", order["text"])
		return gateJSONResponse(map[string]any{"id": 91, "contract": "BTC_USDT", "size": 125, "left": 125, "price": "50001.2", "tif": "gtc", "status": "open"}), nil
	})
	key, _ := tradingdomain.NewIdempotencyKey("limit-gate-1")
	quantity, _ := tradingdomain.NewQuantity(decimal.RequireFromString("0.125"))
	price, _ := tradingdomain.NewPrice(decimal.RequireFromString("50001.23"))
	intent := tradingdomain.OrderIntent{
		ClientOrderID: key, Instrument: tradingdomain.InstrumentID{Venue: "gate", Symbol: "BTC_USDT"},
		Effect: tradingdomain.EffectOpen, PositionSide: tradingdomain.PositionLong, Side: tradingdomain.OrderBuy,
		Type: tradingdomain.OrderTypeLimit, TimeInForce: tradingdomain.TimeInForceGTC, Quantity: quantity, Price: price,
	}
	report, err := venue.SubmitOrder(t.Context(), intent)
	require.NoError(t, err)
	require.Equal(t, "91", report.VenueOrderID)
	require.Equal(t, tradingdomain.OrderOpen, report.State)
	require.Equal(t, "0.125", report.RequestedQuantity.String())
}

func TestGateContractSettingsMapCrossAndIsolatedToOfficialEndpoint(t *testing.T) {
	for _, mode := range []tradingdomain.MarginMode{tradingdomain.MarginCross, tradingdomain.MarginIsolated} {
		t.Run(string(mode), func(t *testing.T) {
			venue := gateCapabilityFixture(t, func(request *http.Request) (*http.Response, error) {
				require.Equal(t, http.MethodPost, request.Method)
				require.True(t, strings.HasSuffix(request.URL.Path, "/futures/usdt/positions/BTC_USDT/leverage"), request.URL.Path)
				if mode == tradingdomain.MarginCross {
					require.Equal(t, "0", request.URL.Query().Get("leverage"))
					require.Equal(t, "5", request.URL.Query().Get("cross_leverage_limit"))
				} else {
					require.Equal(t, "5", request.URL.Query().Get("leverage"))
					require.Empty(t, request.URL.Query().Get("cross_leverage_limit"))
				}
				return gateJSONResponse(map[string]any{"contract": "BTC_USDT", "leverage": map[bool]string{true: "0", false: "5"}[mode == tradingdomain.MarginCross], "cross_leverage_limit": map[bool]string{true: "5", false: ""}[mode == tradingdomain.MarginCross]}), nil
			})
			err := venue.ApplyContractSettings(t.Context(), tradingdomain.InstrumentID{Venue: "gate", Symbol: "BTC_USDT"}, tradingdomain.ContractSettings{Leverage: 5, MarginMode: mode})
			require.NoError(t, err)
		})
	}
}

func TestGateOrderBookConvertsContractsToBaseQuantity(t *testing.T) {
	venue := gateCapabilityFixture(t, func(request *http.Request) (*http.Response, error) {
		require.Equal(t, http.MethodGet, request.Method)
		require.True(t, strings.HasSuffix(request.URL.Path, "/futures/usdt/order_book"), request.URL.Path)
		require.Equal(t, "BTC_USDT", request.URL.Query().Get("contract"))
		require.Equal(t, "2", request.URL.Query().Get("limit"))
		return gateJSONResponse(map[string]any{"bids": []map[string]any{{"p": "50000.1", "s": 200}}, "asks": []map[string]any{{"p": "50001.2", "s": 300}}}), nil
	})
	book, err := venue.OrderBook(t.Context(), tradingdomain.InstrumentID{Venue: "gate", Symbol: "BTC_USDT"}, 2)
	require.NoError(t, err)
	require.Equal(t, "50000.1", book.Bids[0].Price.String())
	require.Equal(t, "0.2", book.Bids[0].Quantity.String())
	require.Equal(t, "0.3", book.Asks[0].Quantity.String())
}

func TestGateResolveOrderByClientOrderText(t *testing.T) {
	venue := gateCapabilityFixture(t, func(request *http.Request) (*http.Response, error) {
		require.Equal(t, http.MethodGet, request.Method)
		require.True(t, strings.HasSuffix(request.URL.Path, "/futures/usdt/orders/t-client-gate-42"), request.URL.Path)
		return gateJSONResponse(map[string]any{"id": 142, "contract": "BTC_USDT", "size": 100, "left": 100, "status": "open", "text": "t-client-gate-42"}), nil
	})
	ref, err := tradingdomain.NewClientOrderReference("client-gate-42")
	require.NoError(t, err)
	report, err := venue.ResolveOrder(t.Context(), tradingdomain.InstrumentID{Venue: "gate", Symbol: "BTC_USDT"}, ref)
	require.NoError(t, err)
	require.Equal(t, "142", report.VenueOrderID)
	require.Equal(t, tradingdomain.OrderOpen, report.State)
}
