package indodax

import (
	"context"
	"errors"
	"testing"

	tradingdomain "nofx/domain/trading"

	"github.com/shopspring/decimal"
)

func TestSpotProtectionIsExplicitlyUnsupported(t *testing.T) {
	trader := &IndodaxTrader{}
	quantity, _ := tradingdomain.NewQuantity(decimal.NewFromInt(1))
	trigger, _ := tradingdomain.NewPrice(decimal.NewFromInt(100))
	for _, kind := range []tradingdomain.ProtectionKind{tradingdomain.ProtectionStopLoss, tradingdomain.ProtectionTakeProfit} {
		intent, err := tradingdomain.NewProtectionIntent("indodax", "BTCIDR", "protect-1", tradingdomain.PositionLong, kind, quantity, trigger)
		if err != nil {
			t.Fatal(err)
		}
		_, err = trader.SubmitProtection(context.Background(), intent)
		if !errors.Is(err, tradingdomain.ErrProtectionUnsupported) {
			t.Fatalf("%s error = %v", kind, err)
		}
	}
}
