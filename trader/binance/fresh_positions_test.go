package binance

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/adshao/go-binance/v2/futures"
	"github.com/stretchr/testify/require"
)

type positionTransport struct{ calls int }

func (p *positionTransport) RoundTrip(*http.Request) (*http.Response, error) {
	p.calls++
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`[{"symbol":"BTCUSDT","positionAmt":"-0.9","markPrice":"100"}]`)), Header: make(http.Header)}, nil
}
func TestFreshPositionsBypassesAndUpdatesCache(t *testing.T) {
	transport := &positionTransport{}
	client := futures.NewClient("test", "test")
	client.HTTPClient = &http.Client{Transport: transport}
	tr := &FuturesTrader{client: client, cacheDuration: time.Minute, positionsCacheTime: time.Now(), cachedPositions: []map[string]any{{"positionAmt": -0.6}}}
	positions, err := tr.GetPositions()
	require.NoError(t, err)
	require.Equal(t, -0.6, positions[0]["positionAmt"])
	positions, err = tr.GetFreshPositions()
	require.NoError(t, err)
	require.Equal(t, -0.9, positions[0]["positionAmt"])
	cached, err := tr.GetPositions()
	require.NoError(t, err)
	require.Equal(t, positions, cached)
	require.Equal(t, 1, transport.calls)
}
