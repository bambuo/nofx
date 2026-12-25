package trader

import (
	"context"
	"errors"
	"testing"

	tradingdomain "nofx/domain/trading"
	"nofx/store"
	"nofx/trader/gate"
	"nofx/trader/indodax"

	"github.com/stretchr/testify/require"
)

// These wrappers expose only the core role. Embedded optional methods on the
// underlying test double must not leak through the static role boundary.
type leverageOnlyVenue struct {
	tradingdomain.DerivativeVenue
	leverageCalls int
}

func (v *leverageOnlyVenue) SetLeverage(context.Context, tradingdomain.InstrumentID, int) error {
	v.leverageCalls++
	return nil
}

func TestContractSettingsExposeLeverageOnlyLimits(t *testing.T) {
	base := &leverageOnlyVenue{DerivativeVenue: &executionStub{}}
	at := &AutoTrader{execution: base, exchange: "kucoin"}
	instrument := mustInstrument(t, "kucoin", "BTCUSDT")
	err := at.configureContract(t.Context(), instrument, tradingdomain.ContractSettings{Leverage: 5, MarginMode: tradingdomain.MarginCross})
	require.ErrorIs(t, err, tradingdomain.ErrUnsupportedCapability)
	require.ErrorContains(t, err, "cannot change margin mode")
	require.Equal(t, 1, base.leverageCalls, "supported leverage setting must still be applied")
}

func TestOptionalCapabilitiesAreDetectedFromDeclaredRole(t *testing.T) {
	base := &executionStub{}
	capped := &leverageOnlyVenue{DerivativeVenue: base}
	_, hasProtection := any(capped).(tradingdomain.ProtectionManager)
	_, hasReviewer := any(capped).(tradingdomain.OpenMarginReviewer)
	require.False(t, hasProtection)
	require.False(t, hasReviewer)
	at := &AutoTrader{execution: capped, exchange: "test"}
	require.Nil(t, at.protectionCapability())
	require.Nil(t, at.openMarginCapability())
	err := at.configureContract(t.Context(), mustInstrument(t, "test", "BTC"), tradingdomain.ContractSettings{Leverage: 2, MarginMode: tradingdomain.MarginCross})
	require.ErrorIs(t, err, tradingdomain.ErrUnsupportedCapability)
	require.ErrorContains(t, err, "cannot change margin mode")
}

func TestSpotVenueCannotSatisfyManagedDerivativeRole(t *testing.T) {
	spot := indodax.NewIndodaxTrader("key", "secret")
	_, derivative := any(spot).(tradingdomain.DerivativeVenue)
	_, protection := any(spot).(tradingdomain.ProtectionManager)
	_, reviewer := any(spot).(tradingdomain.OpenMarginReviewer)
	require.False(t, derivative)
	require.False(t, protection)
	require.False(t, reviewer)

	client := NewExchangeClient(spot, "indodax")
	_, err := client.Positions(t.Context())
	require.ErrorIs(t, err, tradingdomain.ErrUnsupportedCapability)
	require.ErrorContains(t, err, "derivative_positions")
	_, err = client.SubmitOrder(t.Context(), tradingdomain.OrderIntent{})
	require.ErrorIs(t, err, tradingdomain.ErrUnsupportedCapability)
	require.ErrorContains(t, err, "derivative_order")

	strategy := store.GetDefaultStrategyConfig("zh")
	trader, err := NewAutoTrader(AutoTraderConfig{Exchange: "indodax", Name: "spot", InitialBalance: 100, StrategyConfig: &strategy}, nil, "user-1")
	require.Nil(t, trader)
	require.ErrorIs(t, err, tradingdomain.ErrUnsupportedCapability)
	require.ErrorContains(t, err, "does not support managed derivative trading")
}

func TestGateAdvertisesOfficialAtomicMarginSettings(t *testing.T) {
	venue := gate.NewGateTrader("key", "secret")
	_, writer := any(venue).(tradingdomain.ContractSettingsWriter)
	_, leverageOnly := any(venue).(tradingdomain.LeverageConfigurator)
	_, orderBook := any(venue).(tradingdomain.OrderBookReader)
	require.True(t, writer, "Gate applies leverage and margin mode through one official endpoint")
	require.False(t, leverageOnly, "Gate leverage cannot be configured independently from the selected margin mode")
	require.True(t, orderBook)
}

func TestOpenMarginUnavailablePreservesCause(t *testing.T) {
	cause := errors.New("network down")
	basis, err := tradingdomain.NewOpenMarginBasis(tradingdomain.AccountSnapshot{})
	require.Zero(t, basis)
	require.ErrorIs(t, err, tradingdomain.ErrCapabilityUnavailable)
	unavailable := tradingdomain.CapabilityUnavailable("binance", tradingdomain.CapabilityOpenMarginReview, "fresh snapshot failed", cause)
	require.ErrorIs(t, unavailable, tradingdomain.ErrCapabilityUnavailable)
	require.ErrorIs(t, unavailable, cause)
}

type marketOnlyVenue struct {
	tradingdomain.DerivativeVenue
}

func (marketOnlyVenue) OrderCapabilities(context.Context, tradingdomain.InstrumentID) (tradingdomain.OrderCapabilities, error) {
	return tradingdomain.OrderCapabilities{
		OrderTypes: []tradingdomain.OrderType{tradingdomain.OrderTypeMarket},
		Effects:    []tradingdomain.OrderEffect{tradingdomain.EffectOpen, tradingdomain.EffectClose},
	}, nil
}

func TestOrderCapabilityGuardRejectsUnsupportedGridLimitBeforeSubmission(t *testing.T) {
	base := &executionStub{}
	venue := marketOnlyVenue{DerivativeVenue: base}
	at := &AutoTrader{id: "grid-guard", exchange: "gate", execution: venue}
	instrument := mustInstrument(t, "gate", "BTC_USDT")
	key, err := tradingdomain.NewIdempotencyKey("grid-capability-guard")
	require.NoError(t, err)
	price := testPrice(t, "100")
	intent := tradingdomain.OrderIntent{
		ClientOrderID: key, Instrument: instrument, Effect: tradingdomain.EffectOpen,
		PositionSide: tradingdomain.PositionLong, Side: tradingdomain.OrderBuy,
		Type: tradingdomain.OrderTypeLimit, Quantity: testQuantity(t, "1"), Price: price, Leverage: 2,
	}
	_, err = at.submitOrder(t.Context(), intent)
	require.ErrorIs(t, err, tradingdomain.ErrUnsupportedCapability)
	require.ErrorContains(t, err, "order LIMIT open is not supported")
	require.Zero(t, base.request.Quantity.Decimal().Sign(), "unsupported order must never reach venue executor")

	grid := &store.GridStrategyConfig{TotalInvestment: 100, GridCount: 2, Leverage: 2, Symbol: "BTC_USDT"}
	at.config.StrategyConfig = &store.StrategyConfig{GridConfig: grid}
	err = at.initializeGridContext(t.Context())
	require.ErrorIs(t, err, tradingdomain.ErrUnsupportedCapability)
	require.ErrorContains(t, err, "grid requires limit opens")
}
