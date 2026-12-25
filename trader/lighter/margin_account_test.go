package lighter

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	tradingdomain "nofx/domain/trading"

	"github.com/stretchr/testify/require"
)

type marginSnapshotTransport func(*http.Request) (*http.Response, error)

func (f marginSnapshotTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFreshMarginSnapshotVerifiesIndexAndCrossMargin(t *testing.T) {
	const base = `{"account_index":42,"account_trading_mode":0,"cross_asset_value":"210","cross_initial_margin_requirement":"128.5","total_asset_value":"700","collateral":"500","available_balance":"76","total_order_count":1,"pending_order_count":0,"total_isolated_order_count":0,"positions":[{"position":"2","margin_mode":0}]}`
	for _, tc := range []struct{ name, account, orders, wantErr string }{
		{"reported cross data", base, `[{"owner_account_index":42,"order_index":1,"reduce_only":true}]`, ""},
		{"another account", strings.Replace(base, `"account_index":42`, `"account_index":43`, 1), "", "当前交易账户"},
		{"unified account", strings.Replace(base, `"account_trading_mode":0`, `"account_trading_mode":1`, 1), "", "经典"},
		{"missing margin", strings.Replace(base, `"cross_initial_margin_requirement":"128.5"`, `"cross_initial_margin_requirement":null`, 1), "", "有效"},
		{"isolated position", strings.Replace(base, `"margin_mode":0`, `"margin_mode":1`, 1), "", "逐仓敞口"},
		{"allocated isolated collateral", strings.Replace(base, `"position":"2","margin_mode":0`, `"position":"0","margin_mode":1,"allocated_margin":"9"`, 1), "", "逐仓资金"},
		{"isolated order", strings.Replace(base, `"total_isolated_order_count":0`, `"total_isolated_order_count":1`, 1), "", "逐仓挂单"},
		{"unverified orders", base, `[]`, "不一致"},
		{"risk increasing order", base, `[{"owner_account_index":42,"order_index":1,"reduce_only":false}]`, "新增敞口"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			venue := &LighterTraderV2{accountIndex: 42, baseURL: "https://lighter.test", tokenExpiry: time.Now().Add(time.Hour)}
			venue.client = &http.Client{Transport: marginSnapshotTransport(func(r *http.Request) (*http.Response, error) {
				var body string
				switch r.URL.Path {
				case "/api/v1/account":
					require.Equal(t, "index", r.URL.Query().Get("by"))
					require.Equal(t, "42", r.URL.Query().Get("value"))
					body = fmt.Sprintf(`{"code":200,"accounts":[%s],"next_cursor":""}`, tc.account)
				case "/api/v1/accountActiveOrders":
					require.Equal(t, "42", r.URL.Query().Get("account_index"))
					require.Equal(t, "all", r.URL.Query().Get("market_type"))
					require.NotEmpty(t, tc.orders)
					body = fmt.Sprintf(`{"code":200,"orders":%s}`, tc.orders)
				default:
					t.Fatalf("unexpected URL %v", r.URL)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			snapshot, err := venue.FreshAccountSnapshotForOpen(t.Context(), tradingdomain.InstrumentID{}, tradingdomain.MarginCross)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				require.False(t, snapshot.MarginUsedKnown)
				return
			}
			require.NoError(t, err)
			require.True(t, snapshot.MarginUsedKnown)
			require.Equal(t, "210", snapshot.TotalEquity.Amount().String())
			require.Equal(t, "128.5", snapshot.MarginUsed.Amount().String())
			require.Equal(t, "76", snapshot.AvailableBalance.Amount().String())
			_, err = venue.FreshAccountSnapshotForOpen(t.Context(), tradingdomain.InstrumentID{}, tradingdomain.MarginIsolated)
			require.ErrorIs(t, err, tradingdomain.ErrUnsupportedCapability)
			require.ErrorContains(t, err, "isolated margin")
		})
	}
}
