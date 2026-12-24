package binance

import (
	"context"
	"fmt"
	tradingdomain "nofx/domain/trading"
	"nofx/logger"
	"strconv"
	"time"

	"github.com/adshao/go-binance/v2/futures"
	"github.com/shopspring/decimal"
)

// GetPositions 获取所有仓位（带缓存）
func (t *FuturesTrader) GetPositions() ([]map[string]any, error) {
	return t.GetPositionsContext(context.Background())
}

func (t *FuturesTrader) GetPositionsContext(ctx context.Context) ([]map[string]any, error) {
	// 先检查缓存是否有效
	t.positionsCacheMutex.RLock()
	if t.cachedPositions != nil && time.Since(t.positionsCacheTime) < t.cacheDuration {
		cacheAge := time.Since(t.positionsCacheTime)
		cached := t.cachedPositions
		t.positionsCacheMutex.RUnlock()
		logger.Infof("✓ 使用缓存的仓位信息（缓存时间：%.1f 秒前）", cacheAge.Seconds())
		return cached, nil
	}
	t.positionsCacheMutex.RUnlock()
	return t.GetFreshPositionsContext(ctx)
}

// GetFreshPositions 绕过缓存，用于订单风险检查。
func (t *FuturesTrader) GetFreshPositions() ([]map[string]any, error) {
	return t.GetFreshPositionsContext(context.Background())
}

func (t *FuturesTrader) GetFreshPositionsContext(ctx context.Context) ([]map[string]any, error) {
	// 缓存已过期或不存在时调用 API
	logger.Infof("🔄 缓存已过期，正在调用 Binance API 获取仓位信息...")
	positions, err := t.client.NewGetPositionRiskService().Do(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get positions: %w", err)
	}

	var result []map[string]any
	for _, pos := range positions {
		posAmt, _ := strconv.ParseFloat(pos.PositionAmt, 64)
		if posAmt == 0 {
			continue // 跳过数量为零的仓位
		}

		posMap := make(map[string]any)
		posMap["symbol"] = pos.Symbol
		posMap["positionAmt"], _ = strconv.ParseFloat(pos.PositionAmt, 64)
		posMap["entryPrice"], _ = strconv.ParseFloat(pos.EntryPrice, 64)
		posMap["markPrice"], _ = strconv.ParseFloat(pos.MarkPrice, 64)
		posMap["unRealizedProfit"], _ = strconv.ParseFloat(pos.UnRealizedProfit, 64)
		posMap["leverage"], _ = strconv.ParseFloat(pos.Leverage, 64)
		posMap["liquidationPrice"], _ = strconv.ParseFloat(pos.LiquidationPrice, 64)
		// 注意：Binance SDK 不暴露 updateTime 字段，将回退到本地跟踪

		// 判断方向
		if posAmt > 0 {
			posMap["side"] = "long"
		} else {
			posMap["side"] = "short"
		}

		result = append(result, posMap)
	}

	// 更新缓存
	t.positionsCacheMutex.Lock()
	t.cachedPositions = result
	t.positionsCacheTime = time.Now()
	t.positionsCacheMutex.Unlock()

	return result, nil
}

// SetMarginMode 设置保证金模式
func (t *FuturesTrader) SetMarginMode(symbol string, isCrossMargin bool) error {
	var marginType futures.MarginType
	if isCrossMargin {
		marginType = futures.MarginTypeCrossed
	} else {
		marginType = futures.MarginTypeIsolated
	}

	// 尝试设置保证金模式
	err := t.client.NewChangeMarginTypeService().
		Symbol(symbol).
		MarginType(marginType).
		Do(context.Background())

	marginModeStr := "Cross Margin"
	if !isCrossMargin {
		marginModeStr = "Isolated Margin"
	}

	if err != nil {
		// 如果错误消息包含 "No need to change"，保证金模式已是目标值
		if contains(err.Error(), "No need to change margin type") {
			logger.Infof("  ✓ %s 的保证金模式已是 %s", symbol, marginModeStr)
			return nil
		}
		// 如果存在未平仓仓位则无法更改保证金模式，但不影响交易
		if contains(err.Error(), "Margin type cannot be changed if there exists position") {
			logger.Infof("  ⚠️ %s 存在未平仓仓位，无法更改保证金模式，继续使用当前模式", symbol)
			return nil
		}
		// 检测多资产模式（错误码 -4168）
		if contains(err.Error(), "Multi-Assets mode") || contains(err.Error(), "-4168") || contains(err.Error(), "4168") {
			logger.Infof("  ⚠️ %s 检测到多资产模式，强制使用全仓保证金模式", symbol)
			logger.Infof("  💡 提示：如需使用逐仓保证金模式，请在 Binance 禁用多资产模式")
			return nil
		}
		// 检测统一账户 API（组合保证金）
		if contains(err.Error(), "unified") || contains(err.Error(), "portfolio") || contains(err.Error(), "Portfolio") {
			logger.Infof("  ❌ %s 检测到统一账户 API，无法交易期货", symbol)
			return fmt.Errorf("please use 'Spot & Futures Trading' API permission, do not use 'Unified Account API'")
		}
		logger.Infof("  ⚠️ 设置保证金模式失败：%v", err)
		// 不返回错误，让交易继续
		return nil
	}

	logger.Infof("  ✓ %s 的保证金模式已设置为 %s", symbol, marginModeStr)
	return nil
}

// SetLeverage 设置杠杆（带智能检测和冷却期）
func (t *FuturesTrader) SetLeverage(symbol string, leverage int) error {
	// 先尝试从仓位信息获取当前杠杆
	currentLeverage := 0
	positions, err := t.GetPositions()
	if err == nil {
		for _, pos := range positions {
			if pos["symbol"] == symbol {
				if lev, ok := pos["leverage"].(float64); ok {
					currentLeverage = int(lev)
					break
				}
			}
		}
	}

	// 如果当前杠杆已是目标杠杆则跳过
	if currentLeverage == leverage && currentLeverage > 0 {
		logger.Infof("  ✓ %s 的杠杆已是 %dx，无需更改", symbol, leverage)
		return nil
	}

	// 修改杠杆
	_, err = t.client.NewChangeLeverageService().
		Symbol(symbol).
		Leverage(leverage).
		Do(context.Background())

	if err != nil {
		// 如果错误消息包含 "No need to change"，杠杆已是目标值
		if contains(err.Error(), "No need to change") {
			logger.Infof("  ✓ %s 的杠杆已是 %dx", symbol, leverage)
			return nil
		}
		return fmt.Errorf("failed to set leverage: %w", err)
	}

	logger.Infof("  ✓ %s 的杠杆已更改为 %dx", symbol, leverage)

	// 修改杠杆后等待 5 秒（避免冷却期错误）
	logger.Infof("  ⏱ 等待 5 秒冷却期...")
	time.Sleep(5 * time.Second)

	return nil
}

// GetMarketPrice 获取市场价格
func (t *FuturesTrader) GetMarketPrice(symbol string) (float64, error) {
	prices, err := t.client.NewListPricesService().Symbol(symbol).Do(context.Background())
	if err != nil {
		return 0, fmt.Errorf("failed to get price: %w", err)
	}

	if len(prices) == 0 {
		return 0, fmt.Errorf("price not found")
	}

	price, err := strconv.ParseFloat(prices[0].Price, 64)
	if err != nil {
		return 0, err
	}

	return price, nil
}

// CalculatePositionSize 计算仓位规模
func (t *FuturesTrader) CalculatePositionSize(balance, riskPercent, price float64, leverage int) float64 {
	riskAmount := balance * (riskPercent / 100.0)
	positionValue := riskAmount * float64(leverage)
	quantity := positionValue / price
	return quantity
}

// GetMinNotional 获取最低名义价值（Binance 要求）
func (t *FuturesTrader) GetMinNotional(symbol string) float64 {
	// 使用保守默认值 10 USDT，确保订单通过交易所校验
	return 10.0
}

// CheckMinNotional 检查订单是否满足最低名义价值要求
func (t *FuturesTrader) CheckMinNotional(symbol string, quantity float64) error {
	price, err := t.GetMarketPrice(symbol)
	if err != nil {
		return fmt.Errorf("failed to get market price: %w", err)
	}

	notionalValue := quantity * price
	minNotional := t.GetMinNotional(symbol)

	if notionalValue < minNotional {
		return fmt.Errorf(
			"order amount %.2f USDT is below minimum requirement %.2f USDT (quantity: %.4f, price: %.4f)",
			notionalValue, minNotional, quantity, price,
		)
	}

	return nil
}

// GetSymbolPrecision 获取交易对的数量精度
func (t *FuturesTrader) GetSymbolPrecision(symbol string) (int, error) {
	exchangeInfo, err := t.client.NewExchangeInfoService().Do(context.Background())
	if err != nil {
		return 0, fmt.Errorf("failed to get trading rules: %w", err)
	}

	for _, s := range exchangeInfo.Symbols {
		if s.Symbol == symbol {
			// 从 LOT_SIZE 过滤器获取精度
			for _, filter := range s.Filters {
				if filter["filterType"] == "LOT_SIZE" {
					stepSize := filter["stepSize"].(string)
					precision := calculatePrecision(stepSize)
					logger.Infof("  %s 数量精度：%d（stepSize：%s）", symbol, precision, stepSize)
					return precision, nil
				}
			}
		}
	}

	logger.Infof("  ⚠ 未找到 %s 的精度信息，使用默认精度 3", symbol)
	return 3, nil // 默认精度为 3
}

// FormatQuantity 按正确精度格式化数量
func (t *FuturesTrader) FormatQuantity(symbol string, quantity float64) (string, error) {
	precision, err := t.GetSymbolPrecision(symbol)
	if err != nil {
		precision, _ := tradingdomain.NewPrecisionFromDecimals(3)
		return precision.Format(precision.Align(decimal.NewFromFloat(quantity), tradingdomain.RoundNearest)), nil
	}
	valuePrecision, precisionErr := tradingdomain.NewPrecisionFromDecimals(int32(precision))
	if precisionErr != nil {
		return "", precisionErr
	}
	value := decimal.NewFromFloat(quantity)
	return valuePrecision.Format(valuePrecision.Align(value, tradingdomain.RoundNearest)), nil
}

// GetSymbolPricePrecision 获取交易对的价格精度
func (t *FuturesTrader) GetSymbolPricePrecision(symbol string) (int, error) {
	exchangeInfo, err := t.client.NewExchangeInfoService().Do(context.Background())
	if err != nil {
		return 0, fmt.Errorf("failed to get trading rules: %w", err)
	}

	for _, s := range exchangeInfo.Symbols {
		if s.Symbol == symbol {
			// 从 PRICE_FILTER 过滤器获取精度
			for _, filter := range s.Filters {
				if filter["filterType"] == "PRICE_FILTER" {
					tickSize := filter["tickSize"].(string)
					precision := calculatePrecision(tickSize)
					return precision, nil
				}
			}
		}
	}

	// 价格默认使用 2 位小数
	return 2, nil
}

// FormatPrice 将价格格式化为正确精度
func (t *FuturesTrader) FormatPrice(symbol string, price float64) (string, error) {
	precision, err := t.GetSymbolPricePrecision(symbol)
	if err != nil {
		// 如果获取失败，使用默认格式
		return fmt.Sprintf("%.2f", price), nil
	}

	format := fmt.Sprintf("%%.%df", precision)
	return fmt.Sprintf(format, price), nil
}
