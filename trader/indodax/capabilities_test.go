package indodax

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	tradingdomain "nofx/domain/trading"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type spotFixtureTransport func(*http.Request) (*http.Response, error)

func (f spotFixtureTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func spotFixture(body string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func TestIndodaxSpotBalancesKeepAvailableAndHeldSeparate(t *testing.T) {
	venue := NewIndodaxTrader("key", "secret")
	venue.httpClient = &http.Client{Transport: spotFixtureTransport(func(request *http.Request) (*http.Response, error) {
		require.Equal(t, http.MethodPost, request.Method)
		return spotFixture(`{"success":1,"return":{"balance":{"idr":"100000","btc":"0.25","eth":"0"},"balance_hold":{"btc":"0.10"}}}`), nil
	})}
	balances, err := venue.SpotBalances(t.Context())
	require.NoError(t, err)
	require.Len(t, balances, 3)
	byAsset := make(map[tradingdomain.Currency]tradingdomain.SpotBalance, len(balances))
	for _, balance := range balances {
		byAsset[balance.Asset] = balance
	}
	require.Equal(t, "0.25", byAsset["BTC"].Available.String())
	require.Equal(t, "0.1", byAsset["BTC"].Held.String())
	require.Equal(t, "0", byAsset["ETH"].Available.String())
	require.Equal(t, "100000", byAsset["IDR"].Available.String())
}

func TestIndodaxSpotLimitOrderUsesBaseQuantityAndExplicitPrice(t *testing.T) {
	venue := NewIndodaxTrader("key", "secret")
	venue.httpClient = &http.Client{Transport: spotFixtureTransport(func(request *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(request.Body)
		require.NoError(t, err)
		values, err := url.ParseQuery(string(body))
		require.NoError(t, err)
		require.Equal(t, "trade", values.Get("method"))
		require.Equal(t, "btc_idr", values.Get("pair"))
		require.Equal(t, "sell", values.Get("type"))
		require.Equal(t, "500000000", values.Get("price"))
		require.Equal(t, "0.25000000", values.Get("btc"))
		require.Equal(t, "limit", values.Get("order_type"))
		return spotFixture(`{"success":1,"return":{"order_id":"42"}}`), nil
	})}
	quantity, _ := tradingdomain.NewQuantity(decimal.RequireFromString("0.25"))
	price, _ := tradingdomain.NewPrice(decimal.RequireFromString("500000000"))
	intent, err := tradingdomain.NewSpotLimitIntent("indodax", "BTCIDR", "spot-sell-1", tradingdomain.OrderSell, quantity, price)
	require.NoError(t, err)
	report, err := venue.SubmitSpotOrder(t.Context(), intent)
	require.NoError(t, err)
	require.Equal(t, "42", report.VenueOrderID)
	require.Equal(t, tradingdomain.EffectSpot, report.Effect)
	require.Equal(t, tradingdomain.OrderOpen, report.State)
}

func TestIndodaxSpotMarketOrdersUseOfficialAmountFields(t *testing.T) {
	for _, tc := range []struct {
		name, side, amountField, amount string
		build                           func() (tradingdomain.SpotOrderIntent, error)
	}{
		{"market sell", "sell", "btc", "0.25000000", func() (tradingdomain.SpotOrderIntent, error) {
			quantity, _ := tradingdomain.NewQuantity(decimal.RequireFromString("0.25"))
			return tradingdomain.NewSpotMarketSellIntent("indodax", "BTCIDR", "market-sell-1", quantity)
		}},
		{"market buy", "buy", "idr", "100000", func() (tradingdomain.SpotOrderIntent, error) {
			amount := tradingdomain.NewMoney(decimal.RequireFromString("100000"), "IDR")
			return tradingdomain.NewSpotMarketBuyIntent("indodax", "BTCIDR", "market-buy-1", amount)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			venue := NewIndodaxTrader("key", "secret")
			venue.httpClient = &http.Client{Transport: spotFixtureTransport(func(request *http.Request) (*http.Response, error) {
				body, _ := io.ReadAll(request.Body)
				values, err := url.ParseQuery(string(body))
				require.NoError(t, err)
				require.Equal(t, "trade", values.Get("method"))
				require.Equal(t, tc.side, values.Get("type"))
				require.Equal(t, "market", values.Get("order_type"))
				require.Equal(t, tc.amount, values.Get(tc.amountField))
				require.Empty(t, values.Get("price"))
				require.NotEmpty(t, values.Get("client_order_id"))
				return spotFixture(`{"success":1,"return":{"order_id":"88"}}`), nil
			})}
			intent, err := tc.build()
			require.NoError(t, err)
			report, err := venue.SubmitSpotOrder(t.Context(), intent)
			require.NoError(t, err)
			require.Equal(t, "88", report.VenueOrderID)
			require.Equal(t, tradingdomain.EffectSpot, report.Effect)
			require.Equal(t, tradingdomain.OrderOpen, report.State)
			require.False(t, report.LimitPrice.IsPositive())
		})
	}
}

func TestIndodaxOrderBookUsesOfficialDepthEndpoint(t *testing.T) {
	venue := NewIndodaxTrader("key", "secret")
	venue.httpClient = &http.Client{Transport: spotFixtureTransport(func(request *http.Request) (*http.Response, error) {
		require.Equal(t, http.MethodGet, request.Method)
		require.True(t, strings.HasSuffix(request.URL.Path, "/depth/btcidr"), request.URL.Path)
		return spotFixture(`{"buy":[[500000000,"0.25"],[499000000,"1.5"]],"sell":[[501000000,"0.4"]]}`), nil
	})}
	book, err := venue.OrderBook(t.Context(), tradingdomain.InstrumentID{Venue: "indodax", Symbol: "BTCIDR"}, 1)
	require.NoError(t, err)
	require.Len(t, book.Bids, 1)
	require.Equal(t, "500000000", book.Bids[0].Price.String())
	require.Equal(t, "0.25", book.Bids[0].Quantity.String())
	require.Equal(t, "501000000", book.Asks[0].Price.String())
	require.Equal(t, "0.4", book.Asks[0].Quantity.String())
}

func TestIndodaxResolveOrderByOfficialClientOrderID(t *testing.T) {
	venue := NewIndodaxTrader("key", "secret")
	venue.httpClient = &http.Client{Transport: spotFixtureTransport(func(request *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(request.Body)
		values, err := url.ParseQuery(string(body))
		require.NoError(t, err)
		require.Equal(t, "getOrderByClientOrderId", values.Get("method"))
		require.Equal(t, "spot-client-42", values.Get("client_order_id"))
		return spotFixture(`{"success":1,"return":{"order_id":"42","client_order_id":"spot-client-42","price":"500000000","type":"sell","status":"filled"}}`), nil
	})}
	ref, err := tradingdomain.NewClientOrderReference("spot-client-42")
	require.NoError(t, err)
	report, err := venue.ResolveOrder(t.Context(), tradingdomain.InstrumentID{Venue: "indodax", Symbol: "BTCIDR"}, ref)
	require.NoError(t, err)
	require.Equal(t, "42", report.VenueOrderID)
	require.Equal(t, ref.ClientOrderID, report.ClientOrderID)
	require.Equal(t, tradingdomain.OrderFilled, report.State)
	require.Equal(t, "500000000", report.LimitPrice.String())
}

func TestIndodaxSpotTradeHistoryRequiresDedicatedTAPI2Credentials(t *testing.T) {
	venue := NewIndodaxTrader("v1-key", "v1-secret")
	_, err := venue.SpotTrades(t.Context(), tradingdomain.SpotTradeQuery{Instrument: tradingdomain.InstrumentID{Venue: "indodax", Symbol: "BTCIDR"}})
	require.ErrorIs(t, err, tradingdomain.ErrUnsupportedCapability)
	require.ErrorContains(t, err, "dedicated Trade API 2.0 credentials")
}

func TestIndodaxSpotTradeHistoryUsesOfficialTAPI2QueryAndSignature(t *testing.T) {
	venue := NewIndodaxTrader("v1-key", "v1-secret")
	venue.ConfigureTAPI2("tapi2-key", "tapi2-secret")
	venue.httpClient = &http.Client{Transport: spotFixtureTransport(func(request *http.Request) (*http.Response, error) {
		require.Equal(t, http.MethodGet, request.Method)
		require.Equal(t, "api.indodax.com", request.URL.Host)
		require.Equal(t, "/api/v2/myTrades", request.URL.Path)
		require.Equal(t, "tapi2-key", request.Header.Get("X-APIKEY"))
		require.Equal(t, "application/json", request.Header.Get("Accept"))
		query := request.URL.Query()
		require.Equal(t, "btcidr", query.Get("symbol"))
		require.Equal(t, "spot-client-1", query.Get("clientOrderId"))
		require.Equal(t, "100", query.Get("limit"))
		require.Equal(t, "5000", query.Get("recvWindow"))
		require.NotEmpty(t, query.Get("timestamp"))
		mac := hmac.New(sha256.New, []byte("tapi2-secret"))
		_, _ = mac.Write([]byte(request.URL.RawQuery))
		require.Equal(t, hex.EncodeToString(mac.Sum(nil)), request.Header.Get("Sign"))
		return spotFixture("{\"data\":[{\"tradeId\":\"72057594037936570\",\"orderId\":\"btcidr-limit-3568\",\"clientOrderId\":\"spot-client-1\",\"symbol\":\"btcidr\",\"price\":\"1000000000\",\"qty\":\"0.1\",\"quoteQty\":\"100000000\",\"commission\":\"200000\",\"commissionAsset\":\"idr\",\"isBuyer\":true,\"isMaker\":false,\"time\":1723442692520}]}"), nil
	})}
	start := time.UnixMilli(1723442600000)
	end := start.Add(time.Hour)
	clientKey, _ := tradingdomain.NewIdempotencyKey("spot-client-1")
	trades, err := venue.SpotTrades(t.Context(), tradingdomain.SpotTradeQuery{
		Instrument: tradingdomain.InstrumentID{Venue: "indodax", Symbol: "BTCIDR"}, ClientOrderID: clientKey,
		StartTime: start, EndTime: end, Limit: 100,
	})
	require.NoError(t, err)
	require.Len(t, trades, 1)
	trade := trades[0]
	require.Equal(t, "72057594037936570", trade.TradeID)
	require.Equal(t, "btcidr-limit-3568", trade.OrderID)
	require.Equal(t, clientKey, trade.ClientOrderID)
	require.Equal(t, tradingdomain.OrderBuy, trade.Side)
	require.Equal(t, "1000000000", trade.Price.String())
	require.Equal(t, "0.1", trade.Quantity.String())
	require.Equal(t, "100000000", trade.QuoteQuantity.Amount().String())
	require.Equal(t, tradingdomain.Currency("IDR"), trade.QuoteQuantity.Currency())
	require.Equal(t, "200000", trade.Commission.Amount().String())
	require.Equal(t, tradingdomain.Currency("IDR"), trade.Commission.Currency())
	require.False(t, trade.IsMaker)
	require.Equal(t, time.UnixMilli(1723442692520).UTC(), trade.ExecutedAt)
}

func TestIndodaxSpotTradeHistoryValidatesQueryAndClassifiesAPIErrors(t *testing.T) {
	venue := NewIndodaxTrader("v1", "v1")
	venue.ConfigureTAPI2("tapi2-key", "tapi2-secret")
	instrument := tradingdomain.InstrumentID{Venue: "indodax", Symbol: "BTCIDR"}
	start := time.UnixMilli(1_723_442_600_000)
	for _, query := range []tradingdomain.SpotTradeQuery{
		{Instrument: instrument, Limit: 9},
		{Instrument: instrument, StartTime: start, EndTime: start.Add(8 * 24 * time.Hour)},
		{Instrument: instrument, EndTime: start, StartTime: start.Add(time.Hour)},
		{Instrument: instrument, OrderID: "order-1", ClientOrderID: "client-1"},
	} {
		_, err := venue.SpotTrades(t.Context(), query)
		require.Error(t, err)
		require.NotErrorIs(t, err, tradingdomain.ErrUnsupportedCapability)
	}
	venue.httpClient = &http.Client{Transport: spotFixtureTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusUnauthorized, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("{\"code\":-1002,\"msg\":\"Invalid credentials\"}"))}, nil
	})}
	_, err := venue.SpotTrades(t.Context(), tradingdomain.SpotTradeQuery{Instrument: instrument})
	require.ErrorIs(t, err, tradingdomain.ErrCapabilityUnavailable)
	require.ErrorContains(t, err, "TAPI v2 HTTP 401")
}
