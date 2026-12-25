package bitget

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type marginFixtureTransport func(*http.Request) (*http.Response, error)

func (f marginFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFreshAccountMarginFixture(t *testing.T) {
	for _, tc := range []struct {
		name, response string
		known          bool
	}{
		{"single", `{"code":"00000","data":[{"marginCoin":"USDT","accountEquity":"100","available":"70","crossedMargin":"20","isolatedMargin":"5","assetMode":"single"}]}`, true},
		{"union", `{"code":"00000","data":[{"marginCoin":"USDT","accountEquity":"100","available":"70","crossedMargin":"20","isolatedMargin":"5","assetMode":"union"}]}`, false},
		{"missing", `{"code":"00000","data":[{"marginCoin":"USDT","accountEquity":"100","available":"70","crossedMargin":"20","assetMode":"single"}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			venue := &BitgetTrader{cacheDuration: time.Hour, httpClient: &http.Client{Transport: marginFixtureTransport(func(r *http.Request) (*http.Response, error) {
				require.Equal(t, bitgetAccountPath, r.URL.Path)
				calls++
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(tc.response))}, nil
			})}}
			_, err := venue.AccountSnapshot(t.Context())
			require.NoError(t, err)
			snapshot, err := venue.FreshAccountSnapshot(t.Context())
			require.NoError(t, err)
			require.Equal(t, 2, calls)
			require.Equal(t, tc.known, snapshot.MarginUsedKnown)
			if tc.known {
				require.Equal(t, "25", snapshot.MarginUsed.Amount().String())
			}
		})
	}
}
