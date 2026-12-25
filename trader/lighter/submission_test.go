package lighter

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	tradingdomain "nofx/domain/trading"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type submissionTransport func(*http.Request) (*http.Response, error)

func (f submissionTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSendTxReconciliation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		limit    bool
		response string
		code     int
		rejected bool
	}{
		{"stop disconnect", false, "", 0, false},
		{"stop truncated", false, "{", 200, false},
		{"limit disconnect", true, "", 0, false},
		{"limit gateway failure", true, `{"code":502}`, 502, false},
		{"limit query timeout", true, `{"code":200,"tx_hash":"tx"}`, 200, false},
		{"limit rejected", true, `{"code":400,"message":"rejected"}`, 200, true},
		{"stop rejected", false, `{"code":400,"message":"rejected"}`, 400, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := newOfflineTrader(t, &httptest.Server{URL: "http://offline.invalid"})
			var clientID int64
			submissions := 0
			resolve := false
			tr.client = &http.Client{Transport: submissionTransport(func(r *http.Request) (*http.Response, error) {
				code := 200
				body := ""
				switch r.URL.Path {
				case "/api/v1/account":
					body = `{"code":200,"accounts":[{"account_index":123,"positions":[{"symbol":"BTC","position":"2","sign":1}]}]}`
				case "/api/v1/orderBookDetails":
					body = `{"code":200,"order_book_details":[{"symbol":"BTC","last_trade_price":100}]}`
				case "/api/v1/sendTx":
					submissions++
					clientID = readSubmission(t, r).ClientOrderIndex
					if tc.code == 0 {
						return nil, io.ErrUnexpectedEOF
					}
					code, body = tc.code, tc.response
				case "/api/v1/accountOrders":
					if !resolve {
						return nil, io.ErrUnexpectedEOF
					}
					require.Equal(t, fmt.Sprint(clientID), r.URL.Query().Get("client_order_indexes"))
					body = fmt.Sprintf(`{"code":200,"orders":[{"order_index":701,"market_index":300,"client_order_index":%d,"status":"filled","filled_base_amount":"1","filled_quote_amount":"98"}]}`, clientID)
				default:
					t.Fatalf("unexpected path %s", r.URL.Path)
				}
				return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			var saved int64
			if tc.limit {
				quantity, _ := tradingdomain.NewQuantity(decimal.RequireFromString("1.0009"))
				price, _ := tradingdomain.NewPrice(decimal.NewFromInt(99))
				key, _ := tradingdomain.NewIdempotencyKey("limit-1")
				instrument, _ := tradingdomain.NewInstrumentID("lighter", "BTC")
				intent := tradingdomain.OrderIntent{
					ClientOrderID: key, Instrument: instrument, Effect: tradingdomain.EffectOpen,
					PositionSide: tradingdomain.PositionLong, Side: tradingdomain.OrderBuy,
					Type: tradingdomain.OrderTypeLimit, TimeInForce: tradingdomain.TimeInForceGTC,
					Quantity: quantity, Price: price,
				}
				report, err := tr.SubmitOrder(context.Background(), intent)
				require.Error(t, err)
				if tc.rejected {
					require.ErrorContains(t, err, "rejected")
					require.NotEqual(t, tradingdomain.OrderPendingConfirmation, report.State)
					return
				}
				require.Equal(t, tradingdomain.OrderPendingConfirmation, report.State)
				require.Empty(t, report.VenueOrderID)
				require.Equal(t, "1", report.RequestedQuantity.String())
				require.Positive(t, report.ClientOrderIndex)
				saved = report.ClientOrderIndex
			} else {
				quantity, _ := tradingdomain.NewQuantity(decimal.RequireFromString("1"))
				intent, _ := tradingdomain.NewMarketCloseIntent("lighter", "BTC", "close-1", tradingdomain.PositionLong, quantity)
				report, err := tr.SubmitOrder(context.Background(), intent)
				require.Error(t, err)
				if tc.rejected {
					require.ErrorContains(t, err, "rejected")
					return
				}
				require.ErrorIs(t, err, errSubmissionUnknown)
				require.Equal(t, tradingdomain.OrderPendingConfirmation, report.State)
				saved = report.ClientOrderIndex
			}
			require.Positive(t, saved)
			require.Equal(t, clientID, saved)
			resolve = true
			order, err := tr.OrderByClientIndex(context.Background(), mustLighterInstrument(t, "BTC"), saved)
			require.NoError(t, err)
			require.Equal(t, "701", order.VenueOrderID)
			require.Equal(t, tradingdomain.OrderFilled, order.State)
			require.Equal(t, "1", order.FilledQuantity.String())
			require.Equal(t, "98", order.AverageFillPrice.String())
			require.Equal(t, 1, submissions)
		})
	}
}

func mustLighterInstrument(t *testing.T, symbol string) tradingdomain.InstrumentID {
	t.Helper()
	instrument, err := tradingdomain.NewInstrumentID("lighter", symbol)
	require.NoError(t, err)
	return instrument
}
