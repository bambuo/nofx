package indodax

import (
	"errors"
	"testing"

	"nofx/trader/types"
)

func TestSpotProtectionIsExplicitlyUnsupported(t *testing.T) {
	trader := &IndodaxTrader{}
	if err := trader.SetStopLoss("BTCUSDT", "LONG", 1, 100); !errors.Is(err, types.ErrProtectionUnsupported) {
		t.Fatalf("stop loss error = %v", err)
	}
	if err := trader.SetTakeProfit("BTCUSDT", "LONG", 1, 100); !errors.Is(err, types.ErrProtectionUnsupported) {
		t.Fatalf("take profit error = %v", err)
	}
}
