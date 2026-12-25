package aster

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	tradingdomain "nofx/domain/trading"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type asterTestTransport func(*http.Request) (*http.Response, error)

func (f asterTestTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func asterJSONResponse(value any) *http.Response {
	payload, _ := json.Marshal(value)
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(string(payload))),
	}
}

func newTypedAsterTestTrader(t *testing.T, deletes *atomic.Int32) *AsterTrader {
	t.Helper()
	transport := asterTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodDelete && deletes != nil {
			deletes.Add(1)
		}
		var response any
		switch r.URL.Path {
		case "/fapi/v3/balance":
			response = []map[string]any{{
				"asset": "USDT", "availableBalance": "8000.00", "crossUnPnl": "100.50",
				"crossWalletBalance": "10000.00",
			}}
		case "/fapi/v3/positionRisk":
			response = []map[string]any{{
				"symbol": "BTCUSDT", "positionAmt": "0.5", "entryPrice": "50000.00",
				"markPrice": "50500.00", "unRealizedProfit": "250.00",
				"liquidationPrice": "45000.00", "leverage": "10", "positionSide": "LONG",
			}}
		case "/fapi/v3/ticker/price":
			price := "50000.00"
			if r.URL.Query().Get("symbol") == "ETHUSDT" {
				price = "3000.00"
			}
			response = map[string]any{"symbol": r.URL.Query().Get("symbol"), "price": price}
		case "/fapi/v3/exchangeInfo":
			response = map[string]any{"symbols": []map[string]any{{
				"symbol": "BTCUSDT", "pricePrecision": 1, "quantityPrecision": 3,
				"filters": []map[string]any{
					{"filterType": "PRICE_FILTER", "tickSize": "0.1"},
					{"filterType": "LOT_SIZE", "stepSize": "0.001"},
				},
			}}}
		case "/fapi/v3/depth":
			response = map[string]any{
				"bids": [][]string{{"50000", "1.5"}, {"49999", "2.0"}},
				"asks": [][]string{{"50001", "1.0"}},
			}
		case "/fapi/v3/leverage":
			response = map[string]any{"leverage": 10, "symbol": "BTCUSDT"}
		case "/fapi/v3/marginType":
			response = map[string]any{"code": 200, "msg": "success"}
		case "/fapi/v3/order":
			if r.Method == http.MethodPost {
				body, _ := io.ReadAll(r.Body)
				values, _ := url.ParseQuery(string(body))
				quantity := values.Get("quantity")
				if quantity == "" {
					quantity = "0.01"
				}
				price := values.Get("price")
				if price == "" {
					price = "50000"
				}
				response = map[string]any{
					"orderId": 123456, "symbol": "BTCUSDT", "status": "FILLED",
					"side": values.Get("side"), "type": values.Get("type"),
					"origQty": quantity, "executedQty": quantity, "avgPrice": price,
				}
			} else {
				response = map[string]any{"orderId": 123456, "status": "NEW"}
			}
		default:
			response = map[string]any{}
		}
		return asterJSONResponse(response), nil
	})
	privateKey, err := crypto.GenerateKey()
	require.NoError(t, err)
	trader := &AsterTrader{
		ctx:             context.Background(),
		user:            "0x1234567890123456789012345678901234567890",
		signer:          "0xabcdefabcdefabcdefabcdefabcdefabcdefabcd",
		privateKey:      privateKey,
		client:          &http.Client{Transport: transport},
		baseURL:         "http://aster.test",
		symbolPrecision: make(map[string]SymbolPrecision),
	}
	return trader
}

func TestAsterTrader_InterfaceCompliance(t *testing.T) {
	var _ tradingdomain.DerivativeVenue = (*AsterTrader)(nil)
}

func TestAsterTypedVenueContract(t *testing.T) {
	trader := newTypedAsterTestTrader(t, nil)
	ctx := context.Background()
	instrument, err := tradingdomain.NewInstrumentID("aster", "BTCUSDT")
	require.NoError(t, err)

	account, err := trader.AccountSnapshot(ctx)
	require.NoError(t, err)
	require.Equal(t, "10525", account.TotalEquity.Amount().String())
	require.Equal(t, "10275", account.WalletBalance.Amount().String())
	require.Equal(t, "8000", account.AvailableBalance.Amount().String())
	require.Equal(t, "250", account.UnrealizedPnL.Amount().String())
	require.Equal(t, "2525", account.MarginUsed.Amount().String())

	positions, err := trader.Positions(ctx)
	require.NoError(t, err)
	require.Len(t, positions, 1)
	require.Equal(t, tradingdomain.PositionLong, positions[0].Side)
	require.Equal(t, "0.5", positions[0].Quantity.String())

	price, err := trader.MarketPrice(ctx, instrument)
	require.NoError(t, err)
	require.Equal(t, "50000", price.String())
	require.NoError(t, trader.SetLeverage(ctx, instrument, 10))
	require.NoError(t, trader.SetMarginMode(ctx, instrument, tradingdomain.MarginIsolated))

	qty, err := tradingdomain.NewQuantity(decimal.RequireFromString("0.12345"))
	require.NoError(t, err)
	formatted, err := trader.FormatQuantity(ctx, instrument, qty)
	require.NoError(t, err)
	require.Equal(t, "0.123", formatted.Text)
	require.Equal(t, "0.123", formatted.Value.String())

	book, err := trader.OrderBook(ctx, instrument, 5)
	require.NoError(t, err)
	require.Len(t, book.Bids, 2)
	require.Len(t, book.Asks, 1)
	require.Equal(t, "50000", book.Bids[0].Price.String())
	require.Equal(t, "1.5", book.Bids[0].Quantity.String())
}

func TestAsterCloseDoesNotCancelProtectionAfterFill(t *testing.T) {
	var deletes atomic.Int32
	trader := newTypedAsterTestTrader(t, &deletes)
	quantity, err := tradingdomain.NewQuantity(decimal.RequireFromString("0.01"))
	require.NoError(t, err)
	intent, err := tradingdomain.NewMarketCloseIntent("aster", "BTCUSDT", "close-1", tradingdomain.PositionLong, quantity)
	require.NoError(t, err)
	result, err := trader.SubmitOrder(context.Background(), intent)
	require.NoError(t, err)
	require.Equal(t, tradingdomain.OrderFilled, result.State)
	require.Equal(t, "0.01", result.FilledQuantity.String())
	require.Equal(t, "123456", result.VenueOrderID)
	require.Equal(t, int32(0), deletes.Load())
}

func TestNewAsterTrader(t *testing.T) {
	tests := []struct {
		name          string
		privateKeyHex string
		wantError     bool
		errorContains string
	}{
		{
			name:          "successful creation",
			privateKeyHex: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		},
		{
			name:          "invalid private key format",
			privateKeyHex: "invalid_key",
			wantError:     true,
			errorContains: "failed to parse private key",
		},
		{
			name:          "private key with 0x prefix",
			privateKeyHex: "0x0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			trader, err := NewAsterTrader(
				"0x1234567890123456789012345678901234567890",
				"0xabcdefabcdefabcdefabcdefabcdefabcdefabcd",
				tt.privateKeyHex,
			)
			if tt.wantError {
				require.Error(t, err)
				require.True(t, strings.Contains(err.Error(), tt.errorContains))
				require.Nil(t, trader)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, trader)
			require.NotNil(t, trader.privateKey)
		})
	}
}
