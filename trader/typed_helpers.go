package trader

import (
	"context"
	"fmt"

	tradingdomain "nofx/domain/trading"

	"github.com/shopspring/decimal"
)

func (at *AutoTrader) instrument(symbol string) (tradingdomain.InstrumentID, error) {
	return tradingdomain.NewInstrumentID(at.executionVenueName(), symbol)
}

func (at *AutoTrader) marketPrice(ctx context.Context, symbol string) (float64, error) {
	instrument, err := at.instrument(symbol)
	if err != nil {
		return 0, err
	}
	price, err := at.executionVenue().MarketPrice(ctx, instrument)
	if err != nil {
		return 0, err
	}
	return price.Decimal().InexactFloat64(), nil
}

func (at *AutoTrader) submitGridClose(ctx context.Context, symbol, side string, quantity float64) error {
	_, err := at.submitGridCloseReportContext(ctx, symbol, side, quantity)
	return err
}

func (at *AutoTrader) submitGridCloseReportContext(ctx context.Context, symbol, side string, quantity float64) (tradingdomain.OrderReport, error) {
	key := tradingdomain.DeriveIdempotencyKey("grid-close", at.id, symbol, side, fmt.Sprintf("%d", at.cycleNumber+1), fmt.Sprintf("%.12g", quantity))
	return at.submitGridCloseWithKey(ctx, symbol, side, quantity, key)
}

func (at *AutoTrader) submitGridStopCloseContext(ctx context.Context, symbol, side string, quantity float64, levelIndex int, attempt uint64) (tradingdomain.OrderReport, error) {
	key := tradingdomain.DeriveIdempotencyKey("grid-stop", at.id, symbol, side, fmt.Sprintf("%d", at.cycleNumber+1), fmt.Sprintf("level-%d-attempt-%d", levelIndex, attempt), fmt.Sprintf("%.12g", quantity))
	return at.submitGridCloseWithKey(ctx, symbol, side, quantity, key)
}

func (at *AutoTrader) submitGridCloseWithKey(ctx context.Context, symbol, side string, quantity float64, key tradingdomain.IdempotencyKey) (tradingdomain.OrderReport, error) {
	positionSide, err := tradingdomain.ParsePositionSide(side)
	if err != nil {
		return tradingdomain.OrderReport{}, err
	}
	var qty tradingdomain.Quantity
	if quantity > 0 {
		qty, err = tradingdomain.NewQuantity(decimal.NewFromFloat(quantity))
		if err != nil {
			return tradingdomain.OrderReport{}, err
		}
	}
	intent, err := tradingdomain.NewMarketCloseIntent(at.executionVenueName(), symbol, key.String(), positionSide, qty)
	if err != nil {
		return tradingdomain.OrderReport{}, err
	}
	return at.submitOrder(ctx, intent)
}
