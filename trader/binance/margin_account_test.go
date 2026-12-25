package binance

import (
	"net/http"
	"testing"
	"time"

	"github.com/adshao/go-binance/v2/futures"
	"github.com/stretchr/testify/require"
)

func TestFreshMarginUsesUSDTAssetDetails(t *testing.T) {
	sdk := futures.NewClient("test", "test")
	calls := 0
	multi := false
	sdk.HTTPClient = &http.Client{Transport: binanceTestTransport(func(r *http.Request) (*http.Response, error) {
		require.Equal(t, "/fapi/v2/account", r.URL.Path)
		calls++
		return binanceJSONResponse(futures.Account{
			MultiAssetsMargin: multi, TotalMarginBalance: "100", TotalInitialMargin: "0",
			Assets: []*futures.AccountAsset{{Asset: "USDT", MarginBalance: "100", AvailableBalance: "70", PositionInitialMargin: "22", OpenOrderInitialMargin: "5"}},
		}), nil
	})}
	venue := &FuturesTrader{client: sdk, cacheDuration: time.Hour}
	initial, err := venue.AccountSnapshot(t.Context())
	require.NoError(t, err)
	require.True(t, initial.MarginUsedKnown)
	require.Equal(t, "27", initial.MarginUsed.Amount().String())
	multi = true
	current, err := venue.FreshAccountSnapshot(t.Context())
	require.NoError(t, err)
	require.False(t, current.MarginUsedKnown)
	require.Equal(t, 2, calls)
}
