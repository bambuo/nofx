package binance

import (
	"context"
	"fmt"
	"time"

	tradingdomain "nofx/domain/trading"
	"nofx/logger"

	"github.com/adshao/go-binance/v2/futures"
	"github.com/shopspring/decimal"
)

// Positions 获取所有仓位（带缓存）。
func (t *FuturesTrader) Positions(ctx context.Context) ([]tradingdomain.PositionSnapshot, error) {
	t.positionsCacheMutex.RLock()
	if t.cachedPositions != nil && time.Since(t.positionsCacheTime) < t.cacheDuration {
		cached := append([]tradingdomain.PositionSnapshot(nil), t.cachedPositions...)
		t.positionsCacheMutex.RUnlock()
		return cached, nil
	}
	t.positionsCacheMutex.RUnlock()
	return t.freshPositions(ctx)
}

// freshPositions 绕过缓存，用于订单风险检查。
func (t *FuturesTrader) freshPositions(ctx context.Context) ([]tradingdomain.PositionSnapshot, error) {
	positions, err := t.client.NewGetPositionRiskService().Do(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get positions: %w", err)
	}
	result := make([]tradingdomain.PositionSnapshot, 0, len(positions))
	observedAt := time.Now().UTC()
	for _, pos := range positions {
		amount, err := binanceDecimal(pos.PositionAmt)
		if err != nil {
			return nil, fmt.Errorf("position %s positionAmt: %w", pos.Symbol, err)
		}
		if amount.IsZero() {
			continue
		}
		entryRaw, err := binanceDecimal(pos.EntryPrice)
		if err != nil {
			return nil, err
		}
		markRaw, err := binanceDecimal(pos.MarkPrice)
		if err != nil {
			return nil, err
		}
		uplRaw, err := binanceDecimal(pos.UnRealizedProfit)
		if err != nil {
			return nil, err
		}
		leverageRaw, err := binanceDecimal(pos.Leverage)
		if err != nil {
			return nil, err
		}
		liqRaw, err := binanceDecimal(pos.LiquidationPrice)
		if err != nil {
			return nil, err
		}
		instrument, err := tradingdomain.NewInstrumentID("binance", pos.Symbol)
		if err != nil {
			return nil, err
		}
		side := tradingdomain.PositionLong
		if amount.IsNegative() {
			side = tradingdomain.PositionShort
		}
		quantity, err := tradingdomain.NewQuantity(amount.Abs())
		if err != nil {
			return nil, err
		}
		entry, _ := tradingdomain.NewPrice(entryRaw)
		mark, _ := tradingdomain.NewPrice(markRaw)
		liquidation, _ := tradingdomain.NewPrice(liqRaw)
		leverage := int(leverageRaw.IntPart())
		margin := decimal.Zero
		if markRaw.IsPositive() && leverage > 0 {
			margin = amount.Abs().Mul(markRaw).Div(decimal.NewFromInt(int64(leverage)))
		}
		result = append(result, tradingdomain.PositionSnapshot{
			Instrument:       instrument,
			Side:             side,
			Quantity:         quantity,
			EntryPrice:       entry,
			MarkPrice:        mark,
			Leverage:         leverage,
			UnrealizedPnL:    tradingdomain.NewMoney(uplRaw, "USDT"),
			LiquidationPrice: liquidation,
			MarginUsed:       tradingdomain.NewMoney(margin, "USDT"),
			ObservedAt:       observedAt,
		})
	}
	t.positionsCacheMutex.Lock()
	t.cachedPositions = append([]tradingdomain.PositionSnapshot(nil), result...)
	t.positionsCacheTime = time.Now()
	t.positionsCacheMutex.Unlock()
	return result, nil
}

// SetMarginMode 设置保证金模式。
func (t *FuturesTrader) SetMarginMode(ctx context.Context, instrument tradingdomain.InstrumentID, mode tradingdomain.MarginMode) error {
	var marginType futures.MarginType
	switch mode {
	case tradingdomain.MarginCross:
		marginType = futures.MarginTypeCrossed
	case tradingdomain.MarginIsolated:
		marginType = futures.MarginTypeIsolated
	default:
		return fmt.Errorf("invalid Binance margin mode %q", mode)
	}
	err := t.client.NewChangeMarginTypeService().Symbol(instrument.Symbol).MarginType(marginType).Do(ctx)
	marginModeStr := "Cross Margin"
	if mode == tradingdomain.MarginIsolated {
		marginModeStr = "Isolated Margin"
	}
	if err != nil {
		if contains(err.Error(), "No need to change margin type") {
			logger.Infof("  ✓ %s 的保证金模式已是 %s", instrument.Symbol, marginModeStr)
			return nil
		}
		if contains(err.Error(), "Margin type cannot be changed if there exists position") {
			logger.Infof("  ⚠️ %s 存在未平仓仓位，无法更改保证金模式，继续使用当前模式", instrument.Symbol)
			return nil
		}
		if contains(err.Error(), "Multi-Assets mode") || contains(err.Error(), "-4168") || contains(err.Error(), "4168") {
			logger.Infof("  ⚠️ %s 检测到多资产模式，强制使用全仓保证金模式", instrument.Symbol)
			return nil
		}
		if contains(err.Error(), "unified") || contains(err.Error(), "portfolio") || contains(err.Error(), "Portfolio") {
			return fmt.Errorf("please use 'Spot & Futures Trading' API permission, do not use 'Unified Account API'")
		}
		logger.Infof("  ⚠️ 设置保证金模式失败：%v", err)
		return nil
	}
	logger.Infof("  ✓ %s 的保证金模式已设置为 %s", instrument.Symbol, marginModeStr)
	return nil
}

// SetLeverage 设置杠杆。
func (t *FuturesTrader) SetLeverage(ctx context.Context, instrument tradingdomain.InstrumentID, leverage int) error {
	currentLeverage := 0
	if positions, err := t.Positions(ctx); err == nil {
		for _, pos := range positions {
			if pos.Instrument.Symbol == instrument.Symbol {
				currentLeverage = pos.Leverage
				break
			}
		}
	}
	if currentLeverage == leverage && currentLeverage > 0 {
		logger.Infof("  ✓ %s 的杠杆已是 %dx，无需更改", instrument.Symbol, leverage)
		return nil
	}
	_, err := t.client.NewChangeLeverageService().Symbol(instrument.Symbol).Leverage(leverage).Do(ctx)
	if err != nil {
		if contains(err.Error(), "No need to change") {
			logger.Infof("  ✓ %s 的杠杆已是 %dx", instrument.Symbol, leverage)
			return nil
		}
		return fmt.Errorf("failed to set leverage: %w", err)
	}
	logger.Infof("  ✓ %s 的杠杆已更改为 %dx", instrument.Symbol, leverage)
	if ctx == nil {
		ctx = context.Background()
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
	}
	return nil
}

// MarketPrice 获取市场价格。
func (t *FuturesTrader) MarketPrice(ctx context.Context, instrument tradingdomain.InstrumentID) (tradingdomain.Price, error) {
	prices, err := t.client.NewListPricesService().Symbol(instrument.Symbol).Do(ctx)
	if err != nil {
		return tradingdomain.Price{}, fmt.Errorf("failed to get price: %w", err)
	}
	if len(prices) == 0 {
		return tradingdomain.Price{}, fmt.Errorf("price not found")
	}
	price, err := binanceDecimal(prices[0].Price)
	if err != nil {
		return tradingdomain.Price{}, err
	}
	return tradingdomain.NewPrice(price)
}

// CalculatePositionSize 计算仓位规模。
func (t *FuturesTrader) CalculatePositionSize(balance, riskPercent, price float64, leverage int) float64 {
	riskAmount := balance * (riskPercent / 100.0)
	positionValue := riskAmount * float64(leverage)
	return positionValue / price
}

// GetMinNotional 获取最低名义价值。
func (t *FuturesTrader) GetMinNotional(symbol string) float64 {
	return 10.0
}

// CheckMinNotional 检查订单是否满足最低名义价值要求。
func (t *FuturesTrader) CheckMinNotional(ctx context.Context, instrument tradingdomain.InstrumentID, quantity decimal.Decimal) error {
	price, err := t.MarketPrice(ctx, instrument)
	if err != nil {
		return fmt.Errorf("failed to get market price: %w", err)
	}
	notional := quantity.Mul(price.Decimal())
	minNotional := decimal.NewFromFloat(t.GetMinNotional(instrument.Symbol))
	if notional.LessThan(minNotional) {
		return fmt.Errorf(
			"order amount %.2f USDT is below minimum requirement %.2f USDT (quantity: %s, price: %s)",
			notional.InexactFloat64(), minNotional.InexactFloat64(), quantity, price,
		)
	}
	return nil
}

func (t *FuturesTrader) symbolFilter(ctx context.Context, symbol string, filterType string) (map[string]string, error) {
	exchangeInfo, err := t.client.NewExchangeInfoService().Do(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get trading rules: %w", err)
	}
	for _, s := range exchangeInfo.Symbols {
		if s.Symbol != symbol {
			continue
		}
		for _, filter := range s.Filters {
			if filter["filterType"] == filterType {
				result := make(map[string]string, len(filter))
				for key, value := range filter {
					if text, ok := value.(string); ok {
						result[key] = text
					}
				}
				return result, nil
			}
		}
	}
	return nil, fmt.Errorf("%s filter not found for %s", filterType, symbol)
}

func (t *FuturesTrader) symbolPrecision(ctx context.Context, symbol string) (int, error) {
	filter, err := t.symbolFilter(ctx, symbol, "LOT_SIZE")
	if err != nil {
		return 3, nil
	}
	return calculatePrecision(filter["stepSize"]), nil
}

func (t *FuturesTrader) symbolPricePrecision(ctx context.Context, symbol string) (int, error) {
	filter, err := t.symbolFilter(ctx, symbol, "PRICE_FILTER")
	if err != nil {
		return 2, nil
	}
	return calculatePrecision(filter["tickSize"]), nil
}

// GetSymbolPrecision 获取交易对的数量精度。
func (t *FuturesTrader) GetSymbolPrecision(symbol string) (int, error) {
	return t.symbolPrecision(context.Background(), symbol)
}

// GetSymbolPricePrecision 获取交易对的价格精度。
func (t *FuturesTrader) GetSymbolPricePrecision(symbol string) (int, error) {
	return t.symbolPricePrecision(context.Background(), symbol)
}
