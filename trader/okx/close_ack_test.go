package okx

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	tradingdomain "nofx/domain/trading"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type closeTransport func(*http.Request) (*http.Response, error)

func (f closeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func testOKXInstrument() tradingdomain.InstrumentID {
	instrument, _ := tradingdomain.NewInstrumentID("okx", "BTCUSDT")
	return instrument
}

func TestOKXCloseAcceptanceAndPartialFill(t *testing.T) {
	for _, side := range []string{"long", "short"} {
		t.Run(side, func(t *testing.T) {
			client := &OKXTrader{positionMode: "long_short_mode", cacheDuration: time.Minute, instrumentsCacheTime: time.Now(), instrumentsCache: map[string]*OKXInstrument{"BTC-USDT-SWAP": {CtVal: decimal.RequireFromString("0.1"), LotSz: decimal.NewFromInt(1)}}}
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
			positionSide := tradingdomain.PositionLong
			if side == "short" {
				positionSide = tradingdomain.PositionShort
			}
			quantity, err := tradingdomain.NewQuantity(decimal.NewFromInt(1))
			require.NoError(t, err)
			intent, err := tradingdomain.NewMarketCloseIntent("okx", "BTCUSDT", "close-"+side, positionSide, quantity)
			require.NoError(t, err)
			ack, err := client.SubmitOrder(context.Background(), intent)
			require.NoError(t, err)
			require.Equal(t, tradingdomain.OrderOpen, ack.State)
			require.Equal(t, "456", ack.VenueOrderID)
			require.False(t, ack.HasFill())
			require.Nil(t, client.cachedPositions)
			result, err := client.Order(context.Background(), testOKXInstrument(), ack.VenueOrderID)
			require.NoError(t, err)
			require.Equal(t, tradingdomain.OrderCanceled, result.State)
			require.Equal(t, "0.4", result.FilledQuantity.String())
		})
	}
}

func TestOKXNetModeShortDirection(t *testing.T) {
	client := &OKXTrader{positionMode: "net_mode", cacheDuration: time.Minute, instrumentsCacheTime: time.Now(), instrumentsCache: map[string]*OKXInstrument{"BTC-USDT-SWAP": {CtVal: decimal.RequireFromString("0.1"), LotSz: decimal.NewFromInt(1)}}}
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
	positions, err := client.freshPositions(context.Background())
	require.NoError(t, err)
	require.Len(t, positions, 1)
	require.Equal(t, tradingdomain.PositionShort, positions[0].Side)
	require.Equal(t, "1", positions[0].Quantity.String())
	empty, err := tradingdomain.NewQuantity(decimal.Zero)
	require.NoError(t, err)
	intent, err := tradingdomain.NewMarketCloseIntent("okx", "BTC", "close-short", tradingdomain.PositionShort, empty)
	require.NoError(t, err)
	ack, err := client.SubmitOrder(context.Background(), intent)
	require.NoError(t, err)
	require.Equal(t, "buy", submitted["side"])
	require.Equal(t, "789", ack.VenueOrderID)
	require.NotContains(t, submitted, "posSide")
}

func TestOKXOpenReturnsAcceptedSize(t *testing.T) {
	client := &OKXTrader{positionMode: "net_mode", instrumentsCacheTime: time.Now(), instrumentsCache: map[string]*OKXInstrument{"BTC-USDT-SWAP": {CtVal: decimal.RequireFromString("0.1"), LotSz: decimal.NewFromInt(1)}}}
	var submitted map[string]any
	client.httpClient = &http.Client{Transport: closeTransport(func(r *http.Request) (*http.Response, error) {
		response := `{"code":"0","data":[]}`
		if r.Method == "POST" && r.URL.Path == okxOrderPath {
			require.NoError(t, json.NewDecoder(r.Body).Decode(&submitted))
			response = `{"code":"0","data":[{"sCode":"0","ordId":"900"}]}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(response)), Header: make(http.Header)}, nil
	})}
	quantity, err := tradingdomain.NewQuantity(decimal.RequireFromString("0.39"))
	require.NoError(t, err)
	intent, err := tradingdomain.NewMarketOpenIntent("okx", "BTCUSDT", "open-1", tradingdomain.PositionShort, quantity, 5)
	require.NoError(t, err)
	ack, err := client.SubmitOrder(context.Background(), intent)
	require.NoError(t, err)
	require.Equal(t, "900", ack.VenueOrderID)
	require.Equal(t, tradingdomain.OrderOpen, ack.State)
	require.Equal(t, "0.3", ack.RequestedQuantity.String())
	require.Equal(t, "sell", submitted["side"])
	require.Equal(t, "3", submitted["sz"])
	require.NotContains(t, submitted, "posSide")

	limitQty, err := tradingdomain.NewQuantity(decimal.RequireFromString("0.29"))
	require.NoError(t, err)
	limitPrice, err := tradingdomain.NewPrice(decimal.NewFromInt(100))
	require.NoError(t, err)
	key, err := tradingdomain.NewIdempotencyKey("limit-1")
	require.NoError(t, err)
	limitIntent := tradingdomain.OrderIntent{
		ClientOrderID: key, Instrument: testOKXInstrument(), Effect: tradingdomain.EffectOpen,
		PositionSide: tradingdomain.PositionLong, Side: tradingdomain.OrderBuy,
		Type: tradingdomain.OrderTypeLimit, TimeInForce: tradingdomain.TimeInForceGTC,
		Quantity: limitQty, Leverage: 5, Price: limitPrice,
	}
	_, err = client.SubmitOrder(context.Background(), limitIntent)
	require.NoError(t, err)
	require.NotContains(t, submitted, "posSide")
	require.Equal(t, "2", submitted["sz"])
}

func TestOKXOpenAcknowledgementPromotesConfirmedFill(t *testing.T) {
	client := &OKXTrader{positionMode: "net_mode", instrumentsCacheTime: time.Now(), instrumentsCache: map[string]*OKXInstrument{"BTC-USDT-SWAP": {CtVal: decimal.RequireFromString("0.1"), LotSz: decimal.NewFromInt(1)}}}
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
	submitted, err := tradingdomain.NewQuantity(decimal.RequireFromString("0.3"))
	require.NoError(t, err)
	base := tradingdomain.OrderReport{Instrument: testOKXInstrument(), VenueOrderID: "900", State: tradingdomain.OrderUnknown}
	ack, err := client.openAcknowledgement(context.Background(), base, submitted)
	require.NoError(t, err)
	require.Equal(t, tradingdomain.OrderFilled, ack.State)
	require.Equal(t, "0.3", ack.FilledQuantity.String())
	require.Equal(t, "100", ack.AverageFillPrice.String())
	state = "partially_filled"
	ack, err = client.openAcknowledgement(context.Background(), base, submitted)
	require.NoError(t, err)
	require.Equal(t, tradingdomain.OrderOpen, ack.State)
	require.False(t, ack.HasFill())
}
