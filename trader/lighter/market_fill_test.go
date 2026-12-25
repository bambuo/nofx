package lighter

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	tradingdomain "nofx/domain/trading"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScaledQuantity(t *testing.T) {
	for _, tc := range []struct {
		q         float64
		precision int
		units     int64
	}{
		{1.001, 3, 1001}, {1.0019, 3, 1001}, {0.00000001, 8, 1}, {1.999, 0, 1},
		{0.0009, 3, 0}, {-1, 3, 0}, {0, 0, 0}, {1, 19, 0}, {1, -1, 0}, {math.NaN(), 3, 0}, {math.Inf(1), 3, 0}, {1e20, 2, 0},
	} {
		got, err := scaledQuantity(tc.q, tc.precision)
		if tc.units == 0 {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
			require.Equal(t, tc.units, got)
		}
	}
}

func TestMarketOpenConfirmation(t *testing.T) {
	for _, tc := range []struct {
		name, status, base, quote string
		short                     bool
		qty                       float64
		wantState                 tradingdomain.OrderState
		wantErr                   bool
	}{
		{"full", "filled", "1", "102", false, 1, tradingdomain.OrderFilled, false},
		{"partial short", "canceled-not-enough-liquidity", "0.4", "40.8", true, 0.4, tradingdomain.OrderPartiallyFilled, false},
		{"partial long", "canceled", "0.3", "30.6", false, 0.3, tradingdomain.OrderPartiallyFilled, false},
		{"canceled", "canceled", "0", "0", true, 0, tradingdomain.OrderCanceled, true},
		{"malformed", "filled", "invalid", "0", false, 0, tradingdomain.OrderUnknown, true},
		{"unconfirmed", "", "", "", false, 0, tradingdomain.OrderPendingConfirmation, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var clientID int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/accountActiveOrders":
					fmt.Fprint(w, `{"code":200,"orders":[]}`)
				case "/api/v1/orderBookDetails":
					fmt.Fprint(w, `{"code":200,"order_book_details":[{"symbol":"BTC","last_trade_price":100}]}`)
				case "/api/v1/sendTx":
					tx := readSubmission(t, r)
					if tx.BaseAmount != 0 {
						assert.Equal(t, int64(1000), tx.BaseAmount)
						assert.Equal(t, tc.short, tx.IsAsk == 1)
						assert.Zero(t, tx.ReduceOnly)
						clientID = tx.ClientOrderIndex
					}
					fmt.Fprint(w, `{"code":200,"tx_hash":"submitted"}`)
				case "/api/v1/accountOrders":
					assert.Positive(t, clientID)
					assert.Equal(t, fmt.Sprint(clientID), r.URL.Query().Get("client_order_indexes"))
					if tc.status == "" {
						w.WriteHeader(503)
						return
					}
					fmt.Fprintf(w, `{"code":200,"orders":[{"order_index":450,"market_index":300,"client_order_index":%d,"status":"%s","filled_base_amount":"%s","filled_quote_amount":"%s"}]}`, clientID, tc.status, tc.base, tc.quote)
				default:
					t.Errorf("unexpected %s", r.URL.Path)
				}
			}))
			defer server.Close()
			trader := newOfflineTrader(t, server)
			quantity, _ := tradingdomain.NewQuantity(decimal.RequireFromString("1.0009"))
			side := tradingdomain.PositionLong
			if tc.short {
				side = tradingdomain.PositionShort
			}
			intent, err := tradingdomain.NewMarketOpenIntent("lighter", "BTC", "open-"+strings.ReplaceAll(tc.name, " ", "-"), side, quantity, 2)
			require.NoError(t, err)
			result, err := trader.SubmitOrder(context.Background(), intent)
			require.Equal(t, tc.wantState, result.State)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.qty, result.FilledQuantity.Decimal().InexactFloat64())
			require.InDelta(t, 102, result.AverageFillPrice.Decimal().InexactFloat64(), 1e-10)
			require.Equal(t, "450", result.VenueOrderID)
		})
	}
}
