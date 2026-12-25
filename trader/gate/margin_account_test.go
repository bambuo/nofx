package gate

import (
	"github.com/gateio/gateapi-go/v6"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestClassicFuturesMarginWithOrders(t *testing.T) {
	account := gateapi.FuturesAccount{Currency: "USDT", Total: "100", UnrealisedPnl: "0", Available: "80", PositionMargin: "15", OrderMargin: "5"}
	for _, evolved := range []bool{false, true} {
		account.EnableEvolvedClassic = evolved
		if evolved {
			account.PositionMargin, account.CrossInitialMargin, account.IsolatedPositionMargin = "", "12", "3"
		}
		used, known := futuresAccountMargin(account, decimal.NewFromInt(100))
		require.True(t, known)
		require.Equal(t, "20", used.String())
	}
	account.MarginMode = 2
	_, known := futuresAccountMargin(account, decimal.NewFromInt(100))
	require.False(t, known)
	account.MarginMode = 0
	account.IsolatedPositionMargin = ""
	_, known = futuresAccountMargin(account, decimal.NewFromInt(100))
	require.False(t, known)
}
