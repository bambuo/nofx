package lighter

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"nofx/trader/types"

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
				result, err := tr.PlaceLimitOrder(&types.LimitOrderRequest{Symbol: "BTC", Side: "BUY", Quantity: 1.0009, Price: 99})
				require.Error(t, err)
				if tc.rejected {
					require.Nil(t, result)
					require.ErrorContains(t, err, "rejected")
					return
				}
				require.NotNil(t, result)
				require.Equal(t, "PENDING_CONFIRMATION", result.Status)
				require.Empty(t, result.OrderID)
				require.Equal(t, 1.0, result.Quantity)
				saved = result.ClientOrderIndex
			} else {
				result, err := tr.CloseLong("BTC", 1)
				require.Error(t, err)
				if tc.rejected {
					require.Nil(t, result)
					require.ErrorContains(t, err, "rejected")
					return
				}
				require.ErrorIs(t, err, errSubmissionUnknown)
				require.Equal(t, "pending_confirmation", result["status"])
				saved = result["client_order_index"].(int64)
			}
			require.Positive(t, saved)
			require.Equal(t, clientID, saved)
			resolve = true
			order, err := tr.OrderByClientIndex("BTC", saved)
			require.NoError(t, err)
			require.Equal(t, "701", order.OrderID)
			require.Equal(t, "FILLED", order.Status)
			require.Equal(t, 1.0, order.ExecutedQty)
			require.Equal(t, 1, submissions)
		})
	}
}
