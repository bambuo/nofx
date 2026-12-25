package lighter

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	tradingdomain "nofx/domain/trading"

	lighterClient "github.com/elliottech/lighter-go/client"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type offlineNonceClient struct {
	lighterClient.MinimalHTTPClient
}

func (offlineNonceClient) GetNextNonce(int64, uint8) (int64, error) { return 1, nil }

func newOfflineTrader(t *testing.T, server *httptest.Server) *LighterTraderV2 {
	t.Helper()
	signer, err := lighterClient.NewTxClient(offlineNonceClient{}, strings.Repeat("01", 32), 123, 3, 300)
	require.NoError(t, err)
	return &LighterTraderV2{
		authToken:           "test_token",
		tokenExpiry:         time.Now().Add(time.Hour),
		client:              server.Client(),
		baseURL:             server.URL,
		txClient:            signer,
		accountIndex:        123,
		apiKeyIndex:         3,
		marketListCache:     []MarketInfo{{Symbol: "BTC", MarketID: 300, SizeDecimals: 3, PriceDecimals: 2}},
		marketListCacheTime: time.Now(),
	}
}

func TestSDKOrderSerialization(t *testing.T) {
	// 在校验 SDK 签名器并检查到达交易所前的 multipart 载荷。
	const marketID = 300
	for _, tc := range []struct {
		name             string
		isAsk            bool
		orderType, price int
	}{
		{"market", false, 1, 10500},
		{"stop_loss", true, 2, 9500},
		{"take_profit", false, 4, 10500},
		{"cancel", false, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := make(chan string, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/orderBookDetails":
					if r.URL.Query().Get("market_id") != "300" {
						t.Error("incorrect price lookup market")
					}
					fmt.Fprint(w, `{"code":200,"order_book_details":[{"symbol":"BTC","last_trade_price":100}]}`)
				case "/api/v1/accountOrders":
					fmt.Fprintf(w, `{"code":200,"orders":[{"market_index":300,"order_index":999,"client_order_index":%s,"status":"filled","filled_base_amount":"1.001","filled_quote_amount":"100.1"}]}`, r.URL.Query().Get("client_order_indexes"))
				case "/api/v1/sendTx":
					select {
					case payload <- r.FormValue("tx_info"):
					default:
						t.Error("unexpected duplicate submission")
					}
					fmt.Fprint(w, `{"code":200,"tx_hash":"test"}`)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			trader := newOfflineTrader(t, server)
			var err error
			ctx := context.Background()
			instrument, _ := tradingdomain.NewInstrumentID("lighter", "BTC")
			base := tradingdomain.OrderReport{Instrument: instrument}
			switch tc.name {
			case "market":
				quantity, _ := tradingdomain.NewQuantity(decimal.RequireFromString("1.001"))
				side := tradingdomain.PositionLong
				if tc.isAsk {
					side = tradingdomain.PositionShort
				}
				intent, _ := tradingdomain.NewMarketOpenIntent("lighter", "BTC", "market-1", side, quantity, 1)
				_, err = trader.createOrderIntent(ctx, intent, base)
			case "cancel":
				err = trader.cancelOrderContext(ctx, "BTC", "12345")
			default:
				quantity, _ := tradingdomain.NewQuantity(decimal.RequireFromString("1.001"))
				trigger, _ := tradingdomain.NewPrice(decimal.NewFromInt(100))
				positionSide := tradingdomain.PositionShort
				kind := tradingdomain.ProtectionTakeProfit
				if tc.name == "stop_loss" {
					positionSide = tradingdomain.PositionLong
					kind = tradingdomain.ProtectionStopLoss
				}
				key, _ := tradingdomain.NewIdempotencyKey(tc.name)
				intent, _ := tradingdomain.NewProtectionIntent("lighter", "BTC", key.String(), positionSide, kind, quantity, trigger)
				_, err = trader.createProtectionOrderIntent(ctx, intent, base)
			}
			require.NoError(t, err)
			require.Len(t, payload, 1)
			var raw map[string]json.RawMessage
			require.NoError(t, json.Unmarshal([]byte(<-payload), &raw))
			tx := map[string]int64{"MarketIndex": marketID}
			if tc.name == "cancel" {
				tx["Index"] = 12345
			} else {
				tx["BaseAmount"] = 1001
				tx["Price"] = int64(tc.price)
				tx["Type"] = int64(tc.orderType)
				tx["TimeInForce"] = 0
				tx["IsAsk"] = 0
				if tc.isAsk {
					tx["IsAsk"] = 1
				}
				if tc.name != "market" {
					tx["TriggerPrice"] = 10000
					tx["ReduceOnly"] = 1
					var expiry int64
					require.NoError(t, json.Unmarshal(raw["OrderExpiry"], &expiry))
					require.Greater(t, expiry, time.Now().UnixMilli())
				}
			}
			for field, want := range tx {
				require.Equal(t, fmt.Sprint(want), string(raw[field]), field)
			}
		})
	}
}
