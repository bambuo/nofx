package hyperliquid

import (
	"context"
	"fmt"
	"strings"
	"time"

	tradingdomain "nofx/domain/trading"
	"nofx/logger"

	"github.com/shopspring/decimal"
)

// Positions 获取所有仓位（包括 xyz dex 仓位）。
func (t *HyperliquidTrader) Positions(ctx context.Context) ([]tradingdomain.PositionSnapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	accountState, err := t.exchange.Info().UserState(ctx, t.walletAddr)
	if err != nil {
		return nil, fmt.Errorf("failed to get positions: %w", err)
	}
	result := make([]tradingdomain.PositionSnapshot, 0, len(accountState.AssetPositions))
	observedAt := time.Now().UTC()
	for _, assetPos := range accountState.AssetPositions {
		position := assetPos.Position
		snapshot, ok, err := hyperliquidPositionSnapshot(position.Coin+"USDT", position.Szi, position.EntryPx, position.LiquidationPx, position.PositionValue, position.UnrealizedPnl, position.Leverage.Value, observedAt)
		if err != nil {
			return nil, err
		}
		if ok {
			result = append(result, snapshot)
		}
	}

	_, _, xyzPositions, err := t.getXYZDexBalance(ctx)
	if err != nil {
		logger.Infof("⚠️  获取 xyz dex 仓位失败：%v", err)
	} else {
		for _, pos := range xyzPositions {
			symbol := pos.Position.Coin
			if !strings.HasPrefix(symbol, "xyz:") {
				symbol = "xyz:" + symbol
			}
			leverage := pos.Position.Leverage.Value
			if leverage <= 0 {
				leverage = 1
			}
			snapshot, ok, err := hyperliquidPositionSnapshot(symbol, pos.Position.Szi, pos.Position.EntryPx, pos.Position.LiquidationPx, pos.Position.PositionValue, pos.Position.UnrealizedPnl, leverage, observedAt)
			if err != nil {
				return nil, err
			}
			if ok {
				result = append(result, snapshot)
			}
		}
	}
	return result, nil
}

func hyperliquidPositionSnapshot(symbol, sizeRaw string, entryRaw, liquidationRaw *string, valueRaw, pnlRaw string, leverage int, observedAt time.Time) (tradingdomain.PositionSnapshot, bool, error) {
	size, err := decimal.NewFromString(strings.TrimSpace(sizeRaw))
	if err != nil {
		return tradingdomain.PositionSnapshot{}, false, fmt.Errorf("invalid position size %q: %w", sizeRaw, err)
	}
	if size.IsZero() {
		return tradingdomain.PositionSnapshot{}, false, nil
	}
	quantity, err := tradingdomain.NewQuantity(size.Abs())
	if err != nil {
		return tradingdomain.PositionSnapshot{}, false, err
	}
	entry := decimal.Zero
	if entryRaw != nil && *entryRaw != "" {
		entry, err = decimal.NewFromString(*entryRaw)
		if err != nil {
			return tradingdomain.PositionSnapshot{}, false, err
		}
	}
	liquidation := decimal.Zero
	if liquidationRaw != nil && *liquidationRaw != "" {
		liquidation, err = decimal.NewFromString(*liquidationRaw)
		if err != nil {
			return tradingdomain.PositionSnapshot{}, false, err
		}
	}
	positionValue, err := decimal.NewFromString(strings.TrimSpace(valueRaw))
	if err != nil {
		return tradingdomain.PositionSnapshot{}, false, err
	}
	pnl, err := decimal.NewFromString(strings.TrimSpace(pnlRaw))
	if err != nil {
		return tradingdomain.PositionSnapshot{}, false, err
	}
	mark := decimal.Zero
	if !size.IsZero() {
		mark = positionValue.Div(size.Abs())
	}
	if leverage <= 0 {
		leverage = 1
	}
	margin := positionValue.Abs().Div(decimal.NewFromInt(int64(leverage)))
	instrument, err := tradingdomain.NewInstrumentID("hyperliquid", symbol)
	if err != nil {
		return tradingdomain.PositionSnapshot{}, false, err
	}
	side := tradingdomain.PositionLong
	if size.IsNegative() {
		side = tradingdomain.PositionShort
	}
	entryPrice, _ := tradingdomain.NewPrice(entry)
	markPrice, _ := tradingdomain.NewPrice(mark)
	liquidationPrice, _ := tradingdomain.NewPrice(liquidation)
	return tradingdomain.PositionSnapshot{
		Instrument:       instrument,
		Side:             side,
		Quantity:         quantity,
		EntryPrice:       entryPrice,
		MarkPrice:        markPrice,
		Leverage:         leverage,
		UnrealizedPnL:    tradingdomain.NewMoney(pnl, "USDC"),
		LiquidationPrice: liquidationPrice,
		MarginUsed:       tradingdomain.NewMoney(margin, "USDC"),
		ObservedAt:       observedAt,
	}, true, nil
}

// SetMarginMode 设置保证金模式（与 SetLeverage 一起设置）。
func (t *HyperliquidTrader) SetMarginMode(_ context.Context, instrument tradingdomain.InstrumentID, mode tradingdomain.MarginMode) error {
	switch mode {
	case tradingdomain.MarginCross:
		t.isCrossMargin = true
	case tradingdomain.MarginIsolated:
		t.isCrossMargin = false
	default:
		return fmt.Errorf("invalid Hyperliquid margin mode %q", mode)
	}
	logger.Infof("  ✓ %s 将使用 %s 模式", instrument.Symbol, mode)
	return nil
}

// SetLeverage 设置杠杆。
func (t *HyperliquidTrader) SetLeverage(ctx context.Context, instrument tradingdomain.InstrumentID, leverage int) error {
	if ctx == nil {
		ctx = context.Background()
	}
	coin := convertSymbolToHyperliquid(instrument.Symbol)
	if _, err := t.exchange.UpdateLeverage(ctx, leverage, coin, t.isCrossMargin); err != nil {
		return fmt.Errorf("failed to set leverage: %w", err)
	}
	logger.Infof("  ✓ %s 的杠杆已切换为 %dx", instrument.Symbol, leverage)
	return nil
}
