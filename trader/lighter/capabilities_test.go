package lighter

import (
	"testing"

	tradingdomain "nofx/domain/trading"

	"github.com/stretchr/testify/require"
)

func TestLighterContractSettingsAreAtomicAndPreserveMode(t *testing.T) {
	venue := &LighterTraderV2{}
	_, leverageOnly := any(venue).(tradingdomain.LeverageConfigurator)
	_, writer := any(venue).(tradingdomain.ContractSettingsWriter)
	require.False(t, leverageOnly, "leverage updates cannot be advertised independently of margin mode")
	require.True(t, writer)

	require.Equal(t, tradingdomain.MarginCross, venue.configuredMarginMode("BTC"))
	venue.rememberMarginMode("BTC", tradingdomain.MarginIsolated)
	require.Equal(t, tradingdomain.MarginIsolated, venue.configuredMarginMode("BTC"))
	require.Equal(t, tradingdomain.MarginCross, venue.configuredMarginMode("ETH"), "mode is scoped per instrument")

	err := venue.ApplyContractSettings(t.Context(), tradingdomain.InstrumentID{Venue: "lighter", Symbol: "BTC"}, tradingdomain.ContractSettings{Leverage: 3})
	require.ErrorIs(t, err, tradingdomain.ErrUnsupportedCapability)
	require.Equal(t, tradingdomain.MarginIsolated, venue.configuredMarginMode("BTC"), "a rejected partial update must not overwrite recorded mode")
}
