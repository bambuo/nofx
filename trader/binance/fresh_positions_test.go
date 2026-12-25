package binance

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	tradingdomain "nofx/domain/trading"

	"github.com/adshao/go-binance/v2/futures"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type positionTransport struct{ calls int }

func (p *positionTransport) RoundTrip(*http.Request) (*http.Response, error) {
	p.calls++
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`[{"symbol":"BTCUSDT","positionAmt":"-0.9","markPrice":"100","leverage":"10"}]`)), Header: make(http.Header)}, nil
}

func TestFreshPositionsBypassesAndUpdatesCache(t *testing.T) {
	transport := &positionTransport{}
	client := futures.NewClient("test", "test")
	client.HTTPClient = &http.Client{Transport: transport}
	cachedQty, err := tradingdomain.NewQuantity(decimal.RequireFromString("0.6"))
	require.NoError(t, err)
	cachedInstrument, err := tradingdomain.NewInstrumentID("binance", "BTCUSDT")
	require.NoError(t, err)
	tr := &FuturesTrader{
		client: client, cacheDuration: time.Minute, positionsCacheTime: time.Now(),
		cachedPositions: []tradingdomain.PositionSnapshot{{
			Instrument: cachedInstrument, Side: tradingdomain.PositionLong, Quantity: cachedQty,
		}},
	}
	positions, err := tr.Positions(context.Background())
	require.NoError(t, err)
	require.Equal(t, "0.6", positions[0].Quantity.String())
	positions, err = tr.freshPositions(context.Background())
	require.NoError(t, err)
	require.Equal(t, tradingdomain.PositionShort, positions[0].Side)
	require.Equal(t, "0.9", positions[0].Quantity.String())
	cached, err := tr.Positions(context.Background())
	require.NoError(t, err)
	require.Equal(t, positions, cached)
	require.Equal(t, 1, transport.calls)
}
