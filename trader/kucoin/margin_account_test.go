package kucoin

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
		{"USDT", `{"code":"200000","data":{"currency":"USDT","accountEquity":100,"availableBalance":70,"positionMargin":20,"orderMargin":5}}`, true},
		{"missing", `{"code":"200000","data":{"currency":"USDT","accountEquity":100,"availableBalance":70,"positionMargin":20}}`, false},
		{"wrong currency", `{"code":"200000","data":{"currency":"USDC","accountEquity":100,"availableBalance":70,"positionMargin":20,"orderMargin":5}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			venue := &KuCoinTrader{cacheDuration: time.Hour, httpClient: &http.Client{Transport: marginFixtureTransport(func(r *http.Request) (*http.Response, error) {
				require.Equal(t, kucoinAccountPath, r.URL.Path)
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
