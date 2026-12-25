package bybit

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	sdk "github.com/bybit-exchange/bybit.go.api"
	"github.com/stretchr/testify/require"
)

type marginFixtureTransport func(*http.Request) (*http.Response, error)

func (f marginFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFreshMarginRequiresRegularUnifiedAccount(t *testing.T) {
	for _, mode := range []string{"REGULAR_MARGIN", "ISOLATED_MARGIN", "PORTFOLIO_MARGIN"} {
		t.Run(mode, func(t *testing.T) {
			client := sdk.NewBybitHttpClient("test", "test")
			walletReads := 0
			client.HTTPClient = &http.Client{Transport: marginFixtureTransport(func(r *http.Request) (*http.Response, error) {
				var data string
				switch r.URL.Path {
				case "/v5/account/info":
					data = `{"marginMode":"` + mode + `"}`
				case "/v5/account/wallet-balance":
					walletReads++
					data = `{"list":[{"accountType":"UNIFIED","totalEquity":"100","totalAvailableBalance":"72","totalInitialMargin":"28"}]}`
				default:
					t.Fatalf("unexpected path %s", r.URL.Path)
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"retCode":0,"result":` + data + `}`))}, nil
			})}
			venue := &BybitTrader{client: client, cacheDuration: time.Hour}
			cached, err := venue.AccountSnapshot(t.Context())
			require.NoError(t, err)
			require.False(t, cached.MarginUsedKnown)
			fresh, err := venue.FreshAccountSnapshot(t.Context())
			if mode != "REGULAR_MARGIN" {
				require.Error(t, err)
				require.Equal(t, 1, walletReads)
				return
			}
			require.NoError(t, err)
			require.Equal(t, 2, walletReads)
			require.True(t, fresh.MarginUsedKnown)
			require.Equal(t, "28", fresh.MarginUsed.Amount().String())
		})
	}
}
