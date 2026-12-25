package hyperliquid

import (
	"testing"

	tradingdomain "nofx/domain/trading"

	"github.com/stretchr/testify/require"
)

func TestHyperliquidContractSettingsRequireAtomicWrite(t *testing.T) {
	venue := &HyperliquidTrader{isCrossMargin: true}
	_, leverageOnly := any(venue).(tradingdomain.LeverageConfigurator)
	_, writer := any(venue).(tradingdomain.ContractSettingsWriter)
	require.False(t, leverageOnly, "local margin flag alone is not a public trading capability")
	require.True(t, writer)
	require.True(t, venue.crossMargin())
	venue.setCrossMargin(false)
	require.False(t, venue.crossMargin())
	err := venue.ApplyContractSettings(t.Context(), tradingdomain.InstrumentID{Venue: "hyperliquid", Symbol: "BTC"}, tradingdomain.ContractSettings{MarginMode: tradingdomain.MarginIsolated})
	require.ErrorContains(t, err, "require leverage")
	require.False(t, venue.crossMargin(), "failed local validation leaves recorded mode unchanged")
}
