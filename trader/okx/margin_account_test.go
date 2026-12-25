package okx

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFreshMarginRequiresCompleteCrossScope(t *testing.T) {
	for _, tc := range []struct {
		name, level, isolated, frozen string
		want                          bool
	}{
		{"cross", "3", "0", "0", true},
		{"isolated collateral", "3", "1", "0", false},
		{"unattributed order hold", "3", "0", "2", false},
		{"unknown order hold", "3", "0", "", false},
		{"portfolio", "4", "0", "0", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			venue := &OKXTrader{httpClient: &http.Client{Transport: closeTransport(func(r *http.Request) (*http.Response, error) {
				var data string
				switch r.URL.Path {
				case okxAccountConfigPath:
					data = `{"acctLv":"` + tc.level + `"}`
				case okxAccountPath:
					data = `{"totalEq":"100","isoEq":"` + tc.isolated + `","imr":"21","details":[{"ccy":"USDT","availBal":"79","ordFrozen":"` + tc.frozen + `"}]}`
				default:
					t.Fatalf("unexpected path %s", r.URL.Path)
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"code":"0","data":[` + data + `]}`))}, nil
			})}}
			snapshot, err := venue.FreshAccountSnapshot(t.Context())
			if tc.level == "4" {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, snapshot.MarginUsedKnown)
			if tc.want {
				require.Equal(t, "21", snapshot.MarginUsed.Amount().String())
			}
		})
	}
}
