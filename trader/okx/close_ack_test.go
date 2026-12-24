package okx

import (
	"encoding/json"
	"fmt"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"nofx/trader/types"
	"strings"
	"testing"
	"time"
)

type closeTransport func(*http.Request) (*http.Response, error)

func (f closeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOKXCloseAcceptanceAndPartialFill(t *testing.T) {
	for _, side := range []string{"long", "short"} {
		t.Run(side, func(t *testing.T) {
			client := &OKXTrader{positionMode: "long_short_mode", cacheDuration: time.Minute, instrumentsCacheTime: time.Now(), instrumentsCache: map[string]*OKXInstrument{"BTC-USDT-SWAP": {CtVal: 0.1, LotSz: 1}}}
			client.httpClient = &http.Client{Transport: closeTransport(func(r *http.Request) (*http.Response, error) {
				var data string
				switch r.Method + " " + r.URL.Path {
				case "GET " + okxPositionPath:
					data = fmt.Sprintf(`{"instId":"BTC-USDT-SWAP","pos":"10","posSide":"%s","markPx":"100"}`, side)
				case "POST " + okxOrderPath:
					data = `{"sCode":"0","ordId":"456"}`
				case "GET " + okxOrderPath:
					require.Equal(t, "456", r.URL.Query().Get("ordId"))
					data = `{"ordId":"456","state":"canceled","accFillSz":"4","avgPx":"95"}`
				default:
					t.Fatalf("unexpected request %v", r.URL)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"code":"0","data":[` + data + `]}`)), Header: make(http.Header)}, nil
			})}
			closeOrder := client.CloseLong
			if side == "short" {
				closeOrder = client.CloseShort
			}
			ack, err := closeOrder("BTCUSDT", 1)
			require.NoError(t, err)
			require.Equal(t, "NEW", ack["status"])
			require.Nil(t, client.cachedPositions)
			require.NotContains(t, ack, "executedQty")
			result, err := client.GetOrderStatus("BTCUSDT", ack["orderId"].(string))
			require.NoError(t, err)
			require.Equal(t, "CANCELED", result["status"])
			require.Equal(t, 0.4, result["executedQty"])
		})
	}
}

func TestOKXNetModeShortDirection(t *testing.T) {
	client := &OKXTrader{positionMode: "net_mode", cacheDuration: time.Minute, instrumentsCacheTime: time.Now(), instrumentsCache: map[string]*OKXInstrument{"BTC-USDT-SWAP": {CtVal: 0.1, LotSz: 1}}}
	var submitted map[string]any
	client.httpClient = &http.Client{Transport: closeTransport(func(r *http.Request) (*http.Response, error) {
		var data string
		switch r.Method + " " + r.URL.Path {
		case "GET " + okxPositionPath:
			data = `{"instId":"BTC-USDT-SWAP","pos":"-10","posSide":"net","markPx":"100"}`
		case "POST " + okxOrderPath:
			require.NoError(t, json.NewDecoder(r.Body).Decode(&submitted))
			data = `{"sCode":"0","ordId":"789"}`
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"code":"0","data":[` + data + `]}`)), Header: make(http.Header)}, nil
	})}
	positions, err := client.GetFreshPositions()
	require.NoError(t, err)
	require.Len(t, positions, 1)
	require.Equal(t, "short", positions[0]["side"])
	require.InDelta(t, 1.0, positions[0]["positionAmt"], 1e-9)
	ack, err := client.CloseShort("BTC", 0)
	require.NoError(t, err)
	require.Equal(t, "buy", submitted["side"])
	require.Equal(t, "789", ack["orderId"])
	require.NotContains(t, submitted, "posSide")
}

func TestOKXOpenReturnsAcceptedSize(t *testing.T) {
	client := &OKXTrader{positionMode: "net_mode", instrumentsCacheTime: time.Now(), instrumentsCache: map[string]*OKXInstrument{"BTC-USDT-SWAP": {CtVal: 0.1, LotSz: 1}}}
	var submitted map[string]any
	client.httpClient = &http.Client{Transport: closeTransport(func(r *http.Request) (*http.Response, error) {
		response := `{"code":"0","data":[]}`
		if r.Method == "POST" && r.URL.Path == okxOrderPath {
			require.NoError(t, json.NewDecoder(r.Body).Decode(&submitted))
			response = `{"code":"0","data":[{"sCode":"0","ordId":"900"}]}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(response)), Header: make(http.Header)}, nil
	})}
	ack, err := client.OpenShort("BTCUSDT", 0.39, 5)
	require.NoError(t, err)
	require.Equal(t, "900", ack["orderId"])
	require.Equal(t, "NEW", ack["status"])
	require.Equal(t, 0.3, ack["quantity"])
	require.Equal(t, "sell", submitted["side"])
	require.Equal(t, "3", submitted["sz"])
	require.NotContains(t, submitted, "posSide")
	_, err = client.PlaceLimitOrder(&types.LimitOrderRequest{Symbol: "BTCUSDT", Side: "BUY", Price: 100, Quantity: 0.29})
	require.NoError(t, err)
	require.NotContains(t, submitted, "posSide")
	require.Equal(t, "2", submitted["sz"])
}

func TestOKXOpenAcknowledgementPromotesConfirmedFill(t *testing.T) {
	client := &OKXTrader{positionMode: "net_mode", instrumentsCacheTime: time.Now(), instrumentsCache: map[string]*OKXInstrument{"BTC-USDT-SWAP": {CtVal: 0.1, LotSz: 1}}}
	state := "filled"
	client.httpClient = &http.Client{Transport: closeTransport(func(r *http.Request) (*http.Response, error) {
		require.Equal(t, "GET", r.Method)
		require.Equal(t, "900", r.URL.Query().Get("ordId"))
		response := `{"ordId":"900","state":"filled","accFillSz":"3","avgPx":"100"}`
		if state != "filled" {
			response = `{"ordId":"900","state":"partially_filled","accFillSz":"1","avgPx":"100"}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"code":"0","data":[` + response + "]}")), Header: make(http.Header)}, nil
	})}
	ack, err := client.openAcknowledgement("BTCUSDT", "900", 0.3)
	require.NoError(t, err)
	require.Equal(t, "FILLED", ack["status"])
	require.Equal(t, 0.3, ack["executedQty"])
	require.Equal(t, 100.0, ack["avgPrice"])
	state = "partially_filled"
	ack, err = client.openAcknowledgement("BTCUSDT", "900", 0.3)
	require.NoError(t, err)
	require.Equal(t, "NEW", ack["status"])
	require.NotContains(t, ack, "executedQty")
}
