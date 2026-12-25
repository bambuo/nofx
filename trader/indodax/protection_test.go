package indodax

import (
	"testing"

	tradingdomain "nofx/domain/trading"

	"github.com/stretchr/testify/require"
)

func TestSpotProtectionAndContractRolesAreAbsent(t *testing.T) {
	trader := &IndodaxTrader{}
	_, protection := any(trader).(tradingdomain.ProtectionManager)
	_, marginReview := any(trader).(tradingdomain.OpenMarginReviewer)
	_, derivative := any(trader).(tradingdomain.DerivativeVenue)
	_, spot := any(trader).(tradingdomain.SpotVenue)
	_, orderBook := any(trader).(tradingdomain.OrderBookReader)
	_, spotHistory := any(trader).(tradingdomain.SpotTradeHistoryReader)
	require.False(t, protection, "spot venue has no conditional protection orders")
	require.False(t, marginReview, "spot balances are not contract margin")
	require.False(t, derivative, "spot venue must not satisfy managed derivative trading")
	require.True(t, spot)
	require.True(t, orderBook, "Indodax exposes its official public depth endpoint")
	require.True(t, spotHistory, "Indodax exposes TAPI v2 spot trade history with dedicated credentials")
}
