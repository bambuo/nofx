package lighter

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	tradertypes "nofx/trader/types"
)

type submittedOrder struct {
	Index, ClientOrderIndex, BaseAmount, Price, ReduceOnly, IsAsk int64
}

func readSubmission(t *testing.T, r *http.Request) submittedOrder {
	t.Helper()
	var tx submittedOrder
	assert.NoError(t, json.Unmarshal([]byte(r.FormValue("tx_info")), &tx))
	return tx
}

func TestConcurrentLimitConfirmation(t *testing.T) {
	var mu sync.Mutex
	prices := map[int64]int64{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/api/v1/sendTx":
			tx := readSubmission(t, r)
			assert.Positive(t, tx.ClientOrderIndex)
			assert.NotContains(t, prices, tx.ClientOrderIndex)
			prices[tx.ClientOrderIndex] = tx.Price
			fmt.Fprint(w, `{"code":200,"tx_hash":"submitted"}`)
		case "/api/v1/accountOrders":
			assert.Equal(t, "test_token", r.Header.Get("Authorization"))
			id, err := strconv.ParseInt(r.URL.Query().Get("client_order_indexes"), 10, 64)
			assert.NoError(t, err)
			assert.Contains(t, prices, id)
			amount := "0"
			status := "open"
			if prices[id] == 10000 {
				status = "filled"
				amount = "1"
			}
			fmt.Fprintf(w, `{"code":200,"orders":[{"market_index":300,"order_index":99999,"status":"open"},{"market_index":300,"client_order_index":%d,"order_index":%d,"status":"%s","filled_base_amount":"%s"}]}`, id, prices[id], status, amount)
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	}))
	defer server.Close()
	trader := newOfflineTrader(t, server)
	var wg sync.WaitGroup
	for price, status := range map[int]string{100: "FILLED", 101: "NEW"} {
		wg.Go(func() {
			result, err := trader.PlaceLimitOrder(&tradertypes.LimitOrderRequest{Symbol: "BTC", Side: "BUY", Quantity: 1, Price: float64(price)})
			if assert.NoError(t, err) && assert.NotNil(t, result) {
				assert.Equal(t, strconv.Itoa(price*100), result.OrderID)
				assert.Equal(t, status, result.Status)
			}
		})
	}
	wg.Wait()
}

func TestLimitDoesNotAdoptUnrelatedOrder(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/sendTx" {
			fmt.Fprint(w, `{"code":200,"tx_hash":"submitted"}`)
			return
		}
		fmt.Fprint(w, `{"code":200,"orders":[{"market_index":300,"order_index":99999,"status":"open"}]}`)
	}))
	defer server.Close()
	result, err := newOfflineTrader(t, server).PlaceLimitOrder(&tradertypes.LimitOrderRequest{Symbol: "BTC", Side: "BUY", Quantity: 1, Price: 100})
	require.ErrorContains(t, err, "submitted")
	require.NotNil(t, result)
	require.Equal(t, "PENDING_CONFIRMATION", result.Status)
	require.Empty(t, result.OrderID)
	require.Positive(t, result.ClientOrderIndex)
}

const mixedOrders = `{"code":200,"orders":[
 {"market_index":300,"order_index":101,"type":"stop-loss","is_ask":true,"reduce_only":true},
 {"market_index":300,"order_index":102,"type":"take_profit","is_ask":true,"reduce_only":true},
 {"market_index":300,"order_index":103,"type":"limit"},
 {"market_index":300,"order_index":104,"type":"stop_loss_limit","reduce_only":true},
 {"market_index":300,"order_index":105,"type":"take-profit-limit","reduce_only":true},
 {"market_index":300,"order_index":106,"type":"unknown"}]}`

func TestSelectiveCancellation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cancel func(*LighterTraderV2, string) error
		want   []int64
	}{
		{"loss", (*LighterTraderV2).CancelStopLossOrders, []int64{101, 104}},
		{"profit", (*LighterTraderV2).CancelTakeProfitOrders, []int64{102, 105}},
		{"both", (*LighterTraderV2).CancelStopOrders, []int64{101, 102, 104, 105}},
		{"all", (*LighterTraderV2).CancelAllOrders, []int64{101, 102, 103, 104, 105, 106}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/accountActiveOrders" {
					fmt.Fprint(w, mixedOrders)
					return
				}
				tx := readSubmission(t, r)
				got = append(got, tx.Index)
				if tc.name == "all" && (tx.Index == 101 || tx.Index == 105) {
					fmt.Fprint(w, `{"code":400,"message":"rejected"}`)
					return
				}
				fmt.Fprint(w, `{"code":200,"tx_hash":"ok"}`)
			}))
			err := tc.cancel(newOfflineTrader(t, server), "BTC")
			server.Close()
			require.Equal(t, tc.want, got)
			if tc.name == "all" {
				require.ErrorContains(t, err, "101")
				require.ErrorContains(t, err, "105")
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestClosePreservesProtection(t *testing.T) {
	for _, tc := range []struct {
		name          string
		sign          int
		qty           float64
		after, status string
		wantErr       string
		cancel        []int64
	}{
		{"rejected", 1, 0, "2", "", "rejected", nil},
		{"unconfirmed", -1, 0, "2", "", "HTTP 503", nil},
		{"partial long", 1, 1, "1", "filled", "", nil},
		{"partial short", -1, 1, "1", "filled", "", nil},
		{"partial IOC", 1, 0, "1", "canceled-not-enough-liquidity", "PARTIALLY_FILLED", nil},
		{"stale", 1, 0, "2", "filled", "reconcile", nil},
		{"bad size", 1, 0, "bad", "filled", "invalid position", nil},
		{"snapshot unavailable", 1, 0, "0", "filled", "snapshot unavailable", nil},
		{"new protection", 1, 0, "0", "filled", "", []int64{101, 102}},
		{"flat long", 1, 0, "0", "filled", "", []int64{101, 102}},
		{"flat short", -1, 0, "0", "filled", "", []int64{104, 105}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var canceled []int64
			var clientID int64
			var confirmed, flat bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/account":
					size := "2"
					if confirmed {
						size = tc.after
						flat = size == "0"
					}
					fmt.Fprintf(w, `{"code":200,"accounts":[{"account_index":123,"positions":[{"symbol":"BTC","position":"%s","sign":%d}]}]}`, size, tc.sign)
				case "/api/v1/orderBookDetails":
					fmt.Fprint(w, `{"code":200,"order_book_details":[{"symbol":"BTC","last_trade_price":100}]}`)
				case "/api/v1/accountActiveOrders":
					if tc.name == "snapshot unavailable" {
						w.WriteHeader(503)
						return
					}
					if tc.name == "new protection" && confirmed {
						fmt.Fprint(w, strings.Replace(mixedOrders, `"order_index":101`, `"order_index":107,"type":"stop-loss","is_ask":true,"reduce_only":true},{"market_index":300,"order_index":101`, 1))
						return
					}
					fmt.Fprint(w, mixedOrders)
				case "/api/v1/sendTx":
					tx := readSubmission(t, r)
					if tx.Index != 0 {
						assert.True(t, flat)
						canceled = append(canceled, tx.Index)
					} else {
						assert.Zero(t, clientID)
						clientID = tx.ClientOrderIndex
						assert.Positive(t, clientID)
						assert.Equal(t, int64(1), tx.ReduceOnly)
						assert.Equal(t, tc.sign == 1, tx.IsAsk == 1)
						if tc.name == "rejected" {
							fmt.Fprint(w, `{"code":400,"message":"rejected"}`)
							return
						}
					}
					fmt.Fprint(w, `{"code":200,"tx_hash":"ok"}`)
				case "/api/v1/accountOrders":
					if tc.name == "unconfirmed" {
						w.WriteHeader(503)
						return
					}
					confirmed = true
					amount := "2"
					if tc.qty == 1 || tc.name == "partial IOC" {
						amount = "1"
					}
					fmt.Fprintf(w, `{"code":200,"orders":[{"order_index":450,"market_index":300,"client_order_index":%d,"status":"%s","filled_base_amount":"%s"}]}`, clientID, tc.status, amount)
				default:
					t.Errorf("unexpected %s", r.URL.Path)
				}
			}))
			trader := newOfflineTrader(t, server)
			closeSide := trader.CloseLong
			if tc.sign < 0 {
				closeSide = trader.CloseShort
			}
			result, err := closeSide("BTC", tc.qty)
			server.Close()
			require.Positive(t, clientID)
			require.Equal(t, tc.cancel, canceled)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, "FILLED", result["status"])
			require.Equal(t, tc.after, fmt.Sprint(result["remainingQty"]))
		})
	}
}
