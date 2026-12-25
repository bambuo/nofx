package gate

import (
	"context"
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

type gateTestTransport func(*http.Request) (*http.Response, error)

func (f gateTestTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func gateJSONResponse(value any) *http.Response {
	payload, _ := json.Marshal(value)
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(payload)))}
}

func TestGateTrader_InterfaceCompliance(t *testing.T) {
	var _ tradingdomain.DerivativeVenue = (*GateTrader)(nil)
}

func TestNewGateTrader(t *testing.T) {
	for _, tc := range []struct{ name, apiKey, secretKey string }{
		{"success", "test_api_key", "test_secret_key"},
		{"empty api key", "", "test_secret_key"},
		{"empty secret", "test_api_key", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gt := NewGateTrader(tc.apiKey, tc.secretKey)
			require.NotNil(t, gt)
			require.NotNil(t, gt.client)
			require.Equal(t, tc.apiKey, gt.apiKey)
			require.Equal(t, tc.secretKey, gt.secretKey)
		})
	}
}

func TestGateTrader_SymbolConversion(t *testing.T) {
	gt := NewGateTrader("test", "test")
	require.Equal(t, "BTC_USDT", gt.convertSymbol("BTCUSDT"))
	require.Equal(t, "ETH_USDT", gt.convertSymbol("ETHUSDT"))
	require.Equal(t, "BTC_USDT", gt.convertSymbol("BTC_USDT"))
	require.Equal(t, "BTCUSDT", gt.revertSymbol("BTC_USDT"))
	require.Equal(t, "ETHUSDT", gt.revertSymbol("ETH_USDT"))
	require.Equal(t, 15*time.Second, gt.cacheDuration)
}

func TestGateTrader_ClearCache(t *testing.T) {
	gt := NewGateTrader("test", "test")
	account := tradingdomain.AccountSnapshot{Currency: "USDT"}
	positions := []tradingdomain.PositionSnapshot{{}}
	gt.cachedAccount = &account
	gt.cachedPositions = positions
	gt.clearCache()
	require.Nil(t, gt.cachedAccount)
	require.Nil(t, gt.cachedPositions)
}

func TestGateTypedVenueContract(t *testing.T) {
	gt := NewGateTrader("test", "test")
	transport := gateTestTransport(func(r *http.Request) (*http.Response, error) {
		switch {
		case strings.Contains(r.URL.Path, "/futures/usdt/accounts"):
			return gateJSONResponse(map[string]any{"total": "10000.00", "unrealised_pnl": "100.50", "available": "8000.00", "currency": "USDT"}), nil
		case strings.Contains(r.URL.Path, "/futures/usdt/positions"):
			return gateJSONResponse([]map[string]any{{
				"contract": "BTC_USDT", "size": 500, "entry_price": "50000.00", "mark_price": "50500.00",
				"unrealised_pnl": "250.00", "liq_price": "45000.00", "leverage": "10",
			}}), nil
		case strings.Contains(r.URL.Path, "/futures/usdt/contracts/BTC_USDT"):
			return gateJSONResponse(map[string]any{"name": "BTC_USDT", "quanto_multiplier": "0.001", "order_price_round": "0.1"}), nil
		case strings.Contains(r.URL.Path, "/futures/usdt/tickers"):
			return gateJSONResponse([]map[string]any{{"contract": "BTC_USDT", "last": "50000.00"}}), nil
		default:
			return gateJSONResponse(map[string]any{}), nil
		}
	})
	gt.client.GetConfig().HTTPClient = &http.Client{Transport: transport}
	ctx := context.Background()
	instrument, err := tradingdomain.NewInstrumentID("gate", "BTCUSDT")
	require.NoError(t, err)

	account, err := gt.AccountSnapshot(ctx)
	require.NoError(t, err)
	require.Equal(t, "10100.5", account.TotalEquity.Amount().String())
	require.Equal(t, "8000", account.AvailableBalance.Amount().String())

	positions, err := gt.Positions(ctx)
	require.NoError(t, err)
	require.Len(t, positions, 1)
	require.Equal(t, "0.5", positions[0].Quantity.String())
	require.Equal(t, "BTC_USDT", positions[0].Instrument.Symbol)

	price, err := gt.MarketPrice(ctx, instrument)
	require.NoError(t, err)
	require.Equal(t, "50000", price.String())

	qty, _ := tradingdomain.NewQuantity(decimal.RequireFromString("1.25"))
	formatted, err := gt.FormatQuantity(ctx, instrument, qty)
	require.NoError(t, err)
	require.Equal(t, "1250", formatted.Text)
}
