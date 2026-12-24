package gate

import (
	"fmt"
	"math"
	tradingdomain "nofx/domain/trading"
	"nofx/logger"
	"nofx/trader/types"
	"strconv"
	"strings"

	"github.com/antihax/optional"
	"github.com/gateio/gateapi-go/v6"
	"github.com/shopspring/decimal"
)

// SetLeverage 设置 symbol 的杠杆
func (t *GateTrader) SetLeverage(symbol string, leverage int) error {
	symbol = t.convertSymbol(symbol)

	_, _, err := t.client.FuturesApi.UpdatePositionLeverage(t.ctx, "usdt", symbol, fmt.Sprintf("%d", leverage), nil)
	if err != nil {
		// 如果杠杆已设置，Gate.io 可能返回错误
		if strings.Contains(err.Error(), "RISK_LIMIT_EXCEEDED") {
			logger.Warnf("  [Gate] 杠杆 %d 超过 %s 的上限", leverage, symbol)
			return nil
		}
		return fmt.Errorf("failed to set leverage: %w", err)
	}

	logger.Infof("  [Gate] 杠杆已设为 %dx（标的：%s）", leverage, symbol)
	return nil
}

// SetMarginMode 设置保证金模式（全仓或逐仓）
func (t *GateTrader) SetMarginMode(symbol string, isCrossMargin bool) error {
	// Gate.io 使用 leverage=0 表示全仓，正数表示逐仓
	// 这通过带 cross_leverage_limit 的 UpdatePositionLeverage 处理
	// 目前跳过显式保证金模式设置，因为它与杠杆绑定
	logger.Infof("  [Gate] 保证金模式通过杠杆设置（0=全仓）")
	return nil
}

// OpenLong 开多仓
func (t *GateTrader) OpenLong(symbol string, quantity float64, leverage int) (map[string]any, error) {
	symbol = t.convertSymbol(symbol)

	// 先撤销旧订单
	if err := t.CancelAllOrders(symbol); err != nil {
		logger.Infof("  ⚠ 撤销旧挂单失败（可能原本就没有挂单）：%v", err)
	}

	// 设置杠杆
	if err := t.SetLeverage(symbol, leverage); err != nil {
		logger.Warnf("  [Gate] 设置杠杆失败：%v", err)
	}

	// 获取合约信息以计算数量
	contract, err := t.getContract(symbol)
	if err != nil {
		return nil, err
	}

	// Gate 使用合约张数单位（每张合约 = quanto_multiplier 个基础币种）
	// 计算公式：size = quantity / quanto_multiplier
	quantoMultiplier, _ := strconv.ParseFloat(contract.QuantoMultiplier, 64)
	if !(quantoMultiplier > 0) {
		return nil, fmt.Errorf("invalid contract multiplier %v", quantoMultiplier)
	}
	size := int64(math.Floor(quantity / quantoMultiplier))
	if size <= 0 {
		return nil, fmt.Errorf("quantity %v is below one %s contract", quantity, symbol)
	}

	order := gateapi.FuturesOrder{
		Contract: symbol,
		Size:     size, // 多头为正数
		Price:    "0",  // 市价单
		Tif:      "ioc",
		Text:     "t-nofx",
	}

	logger.Infof("  [Gate] 开多：symbol=%s，数量=%d，杠杆=%d", symbol, size, leverage)

	result, _, err := t.client.FuturesApi.CreateFuturesOrder(t.ctx, "usdt", order, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to open long position: %w", err)
	}

	// 清除缓存
	t.clearCache()

	resultMap, err := gateOpenResult(result, t.revertSymbol(symbol), quantoMultiplier)
	if err != nil {
		return nil, fmt.Errorf("failed to confirm position: %w", err)
	}
	logger.Infof("  [Gate] 已开多：orderId=%v，status=%v", resultMap["orderId"], resultMap["status"])
	return resultMap, nil
}

// OpenShort 开空仓
func (t *GateTrader) OpenShort(symbol string, quantity float64, leverage int) (map[string]any, error) {
	symbol = t.convertSymbol(symbol)

	// 先撤销旧订单
	if err := t.CancelAllOrders(symbol); err != nil {
		logger.Infof("  ⚠ 撤销旧挂单失败（可能原本就没有挂单）：%v", err)
	}

	// 设置杠杆
	if err := t.SetLeverage(symbol, leverage); err != nil {
		logger.Warnf("  [Gate] 设置杠杆失败：%v", err)
	}

	// 获取合约信息以计算数量
	contract, err := t.getContract(symbol)
	if err != nil {
		return nil, err
	}

	// Gate 使用合约张数单位
	quantoMultiplier, _ := strconv.ParseFloat(contract.QuantoMultiplier, 64)
	if !(quantoMultiplier > 0) {
		return nil, fmt.Errorf("invalid contract multiplier %v", quantoMultiplier)
	}
	size := int64(math.Floor(quantity / quantoMultiplier))
	if size <= 0 {
		return nil, fmt.Errorf("quantity %v is below one %s contract", quantity, symbol)
	}

	order := gateapi.FuturesOrder{
		Contract: symbol,
		Size:     -size, // 空头为负数
		Price:    "0",   // 市价单
		Tif:      "ioc",
		Text:     "t-nofx",
	}

	logger.Infof("  [Gate] 开空：symbol=%s，数量=%d，杠杆=%d", symbol, -size, leverage)

	result, _, err := t.client.FuturesApi.CreateFuturesOrder(t.ctx, "usdt", order, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to open short position: %w", err)
	}

	// 清除缓存
	t.clearCache()

	resultMap, err := gateOpenResult(result, t.revertSymbol(symbol), quantoMultiplier)
	if err != nil {
		return nil, fmt.Errorf("failed to confirm position: %w", err)
	}
	logger.Infof("  [Gate] 已开空：orderId=%v，status=%v", resultMap["orderId"], resultMap["status"])
	return resultMap, nil
}

// CloseLong 平多仓
func (t *GateTrader) CloseLong(symbol string, quantity float64) (map[string]any, error) {
	symbol = t.convertSymbol(symbol)

	// 如果数量为 0，则获取当前仓位
	if quantity == 0 {
		positions, err := t.GetPositions()
		if err != nil {
			return nil, err
		}
		for _, pos := range positions {
			posSymbol := t.convertSymbol(pos["symbol"].(string))
			if posSymbol == symbol && pos["side"] == "long" {
				quantity = pos["positionAmt"].(float64)
				break
			}
		}
		if quantity == 0 {
			return nil, fmt.Errorf("long position not found for %s", symbol)
		}
	}

	// 获取合约信息以计算数量
	contract, err := t.getContract(symbol)
	if err != nil {
		return nil, err
	}

	quantoMultiplier, _ := strconv.ParseFloat(contract.QuantoMultiplier, 64)
	size := int64(quantity / quantoMultiplier)
	if size <= 0 {
		size = 1
	}

	// 平多 = 卖出（使用 ReduceOnly，而非要求 Size=0 的 Close）
	order := gateapi.FuturesOrder{
		Contract:   symbol,
		Size:       -size, // 用负数平多
		Price:      "0",
		Tif:        "ioc",
		ReduceOnly: true,
		Text:       "t-nofx-close",
	}

	logger.Infof("  [Gate] 平多：symbol=%s，数量=%d", symbol, -size)

	result, _, err := t.client.FuturesApi.CreateFuturesOrder(t.ctx, "usdt", order, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to close long position: %w", err)
	}

	// 清除缓存
	t.clearCache()

	// 从结果解析成交价
	fillPrice, _ := strconv.ParseFloat(result.FillPrice, 64)

	logger.Infof("  [Gate] 已平多：orderId=%d，fillPrice=%.4f", result.Id, fillPrice)

	return map[string]any{
		"orderId":   fmt.Sprintf("%d", result.Id),
		"symbol":    t.revertSymbol(symbol),
		"status":    "FILLED",
		"fillPrice": fillPrice,
		"avgPrice":  fillPrice,
	}, nil
}

// CloseShort 平空仓
func (t *GateTrader) CloseShort(symbol string, quantity float64) (map[string]any, error) {
	symbol = t.convertSymbol(symbol)

	// 如果数量为 0，则获取当前仓位
	if quantity == 0 {
		positions, err := t.GetPositions()
		if err != nil {
			return nil, err
		}
		for _, pos := range positions {
			posSymbol := t.convertSymbol(pos["symbol"].(string))
			if posSymbol == symbol && pos["side"] == "short" {
				quantity = pos["positionAmt"].(float64)
				break
			}
		}
		if quantity == 0 {
			return nil, fmt.Errorf("short position not found for %s", symbol)
		}
	}

	// 确保数量为正数
	if quantity < 0 {
		quantity = -quantity
	}

	// 获取合约信息以计算数量
	contract, err := t.getContract(symbol)
	if err != nil {
		return nil, err
	}

	quantoMultiplier, _ := strconv.ParseFloat(contract.QuantoMultiplier, 64)
	size := int64(quantity / quantoMultiplier)
	if size <= 0 {
		size = 1
	}

	// 平空 = 买入（使用 ReduceOnly，而非要求 Size=0 的 Close）
	order := gateapi.FuturesOrder{
		Contract:   symbol,
		Size:       size, // 用正数平空
		Price:      "0",
		Tif:        "ioc",
		ReduceOnly: true,
		Text:       "t-nofx-close",
	}

	logger.Infof("  [Gate] 平空：symbol=%s，数量=%d", symbol, size)

	result, _, err := t.client.FuturesApi.CreateFuturesOrder(t.ctx, "usdt", order, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to close short position: %w", err)
	}

	// 清除缓存
	t.clearCache()

	// 从结果解析成交价
	fillPrice, _ := strconv.ParseFloat(result.FillPrice, 64)

	logger.Infof("  [Gate] 已平空：orderId=%d，fillPrice=%.4f", result.Id, fillPrice)

	return map[string]any{
		"orderId":   fmt.Sprintf("%d", result.Id),
		"symbol":    t.revertSymbol(symbol),
		"status":    "FILLED",
		"fillPrice": fillPrice,
		"avgPrice":  fillPrice,
	}, nil
}

// GetMarketPrice 获取当前市场价格
func (t *GateTrader) GetMarketPrice(symbol string) (float64, error) {
	symbol = t.convertSymbol(symbol)

	opts := &gateapi.ListFuturesTickersOpts{
		Contract: optional.NewString(symbol),
	}

	tickers, _, err := t.client.FuturesApi.ListFuturesTickers(t.ctx, "usdt", opts)
	if err != nil {
		return 0, fmt.Errorf("failed to get market price: %w", err)
	}

	if len(tickers) == 0 {
		return 0, fmt.Errorf("no ticker data for %s", symbol)
	}

	price, _ := strconv.ParseFloat(tickers[0].Last, 64)
	return price, nil
}

// SetStopLoss 设置止损单
func (t *GateTrader) SetStopLoss(symbol string, positionSide string, quantity, stopPrice float64) error {
	symbol = t.convertSymbol(symbol)

	contract, err := t.getContract(symbol)
	if err != nil {
		return err
	}

	quantoMultiplier, _ := strconv.ParseFloat(contract.QuantoMultiplier, 64)
	size := int64(quantity / quantoMultiplier)
	if size <= 0 {
		size = 1
	}

	// 对于多头仓位，止损表示价格下跌时卖出
	// 对于空头仓位，止损表示价格上涨时买入
	if strings.ToUpper(positionSide) == "LONG" {
		size = -size
	}

	// 使用价格触发单
	trigger := gateapi.FuturesPriceTriggeredOrder{
		Initial: gateapi.FuturesInitialOrder{
			Contract:   symbol,
			Size:       size,
			Price:      "0", // 市价单
			Tif:        "ioc",
			ReduceOnly: true,
			Close:      true,
		},
		Trigger: gateapi.FuturesPriceTrigger{
			StrategyType: 0, // 平仓
			PriceType:    0, // 最新价格
			Price:        fmt.Sprintf("%.8f", stopPrice),
			Rule:         1, // 价格 <= 触发价
		},
	}

	if strings.ToUpper(positionSide) == "SHORT" {
		trigger.Trigger.Rule = 2 // 空头止损时价格 >= 触发价
	}

	_, _, err = t.client.FuturesApi.CreatePriceTriggeredOrder(t.ctx, "usdt", trigger)
	if err != nil {
		return fmt.Errorf("failed to set stop loss: %w", err)
	}

	logger.Infof("  [Gate] 止损已设置：%s @ %.4f", symbol, stopPrice)
	return nil
}

// SetTakeProfit 设置止盈单
func (t *GateTrader) SetTakeProfit(symbol string, positionSide string, quantity, takeProfitPrice float64) error {
	symbol = t.convertSymbol(symbol)

	contract, err := t.getContract(symbol)
	if err != nil {
		return err
	}

	quantoMultiplier, _ := strconv.ParseFloat(contract.QuantoMultiplier, 64)
	size := int64(quantity / quantoMultiplier)
	if size <= 0 {
		size = 1
	}

	// 对于多头仓位，止盈表示价格上涨时卖出
	// 对于空头仓位，止盈表示价格下跌时买入
	if strings.ToUpper(positionSide) == "LONG" {
		size = -size
	}

	trigger := gateapi.FuturesPriceTriggeredOrder{
		Initial: gateapi.FuturesInitialOrder{
			Contract:   symbol,
			Size:       size,
			Price:      "0", // 市价单
			Tif:        "ioc",
			ReduceOnly: true,
			Close:      true,
		},
		Trigger: gateapi.FuturesPriceTrigger{
			StrategyType: 0, // 平仓
			PriceType:    0, // 最新价格
			Price:        fmt.Sprintf("%.8f", takeProfitPrice),
			Rule:         2, // 多头止盈时价格 >= 触发价
		},
	}

	if strings.ToUpper(positionSide) == "SHORT" {
		trigger.Trigger.Rule = 1 // 空头止盈时价格 <= 触发价
	}

	_, _, err = t.client.FuturesApi.CreatePriceTriggeredOrder(t.ctx, "usdt", trigger)
	if err != nil {
		return fmt.Errorf("failed to set take profit: %w", err)
	}

	logger.Infof("  [Gate] 止盈已设置：%s @ %.4f", symbol, takeProfitPrice)
	return nil
}

// CancelStopLossOrders 撤销止损单
func (t *GateTrader) CancelStopLossOrders(symbol string) error {
	return t.cancelTriggerOrders(symbol, "stop_loss")
}

// CancelTakeProfitOrders 撤销止盈单
func (t *GateTrader) CancelTakeProfitOrders(symbol string) error {
	return t.cancelTriggerOrders(symbol, "take_profit")
}

// cancelTriggerOrders 撤销指定类型的触发单
func (t *GateTrader) cancelTriggerOrders(symbol string, orderType string) error {
	symbol = t.convertSymbol(symbol)

	opts := &gateapi.ListPriceTriggeredOrdersOpts{
		Contract: optional.NewString(symbol),
	}

	orders, _, err := t.client.FuturesApi.ListPriceTriggeredOrders(t.ctx, "usdt", "open", opts)
	if err != nil {
		return err
	}

	for _, order := range orders {
		// 根据触发规则和仓位判断是止损还是止盈
		// 为简化处理，撤销所有匹配 symbol 的订单
		_, _, err := t.client.FuturesApi.CancelPriceTriggeredOrder(t.ctx, "usdt", fmt.Sprintf("%d", order.Id))
		if err != nil {
			logger.Warnf("  [Gate] 撤销触发单 %d 失败：%v", order.Id, err)
		}
	}

	return nil
}

// CancelAllOrders 撤销 symbol 的所有挂单
func (t *GateTrader) CancelAllOrders(symbol string) error {
	symbol = t.convertSymbol(symbol)

	// 撤销普通订单
	_, _, err := t.client.FuturesApi.CancelFuturesOrders(t.ctx, "usdt", symbol, nil)
	if err != nil {
		// 如果没有可撤销订单则忽略
		if !strings.Contains(err.Error(), "ORDER_NOT_FOUND") {
			logger.Warnf("  [Gate] 撤销订单出错：%v", err)
		}
	}

	// 撤销触发单
	t.cancelTriggerOrders(symbol, "")

	return nil
}

// CancelStopOrders 撤销所有条件单（止损与止盈）
func (t *GateTrader) CancelStopOrders(symbol string) error {
	t.CancelStopLossOrders(symbol)
	t.CancelTakeProfitOrders(symbol)
	return nil
}

// FormatQuantity 按正确精度格式化数量
func (t *GateTrader) FormatQuantity(symbol string, quantity float64) (string, error) {
	contract, err := t.getContract(symbol)
	if err != nil {
		return fmt.Sprintf("%.4f", quantity), nil
	}

	// Gate 使用 quanto_multiplier 计算合约规模
	quantoMultiplier, _ := strconv.ParseFloat(contract.QuantoMultiplier, 64)
	if quantoMultiplier > 0 {
		integerPrecision, precisionErr := tradingdomain.NewPrecisionFromDecimals(0)
		if precisionErr != nil {
			return "", precisionErr
		}
		contracts := decimal.NewFromFloat(quantity).Div(decimal.NewFromFloat(quantoMultiplier))
		return integerPrecision.Format(integerPrecision.Align(contracts, tradingdomain.RoundDown)), nil
	}
	precision, err := tradingdomain.NewPrecisionFromDecimals(4)
	if err != nil {
		return "", err
	}
	value := decimal.NewFromFloat(quantity)
	return precision.Format(precision.Align(value, tradingdomain.RoundNearest)), nil
}

// GetOrderStatus 获取订单状态
func (t *GateTrader) GetOrderStatus(symbol string, orderID string) (map[string]any, error) {
	symbol = t.convertSymbol(symbol)

	order, _, err := t.client.FuturesApi.GetFuturesOrder(t.ctx, "usdt", orderID)
	if err != nil {
		return nil, fmt.Errorf("failed to get order status: %w", err)
	}

	fillPrice, _ := strconv.ParseFloat(order.FillPrice, 64)
	tkFee, _ := strconv.ParseFloat(order.Tkfr, 64)
	mkFee, _ := strconv.ParseFloat(order.Mkfr, 64)
	totalFee := tkFee + mkFee

	// 获取 quanto_multiplier 以将合约张数转换为实际数量
	quantoMultiplier := 1.0
	contract, contractErr := t.getContract(symbol)
	if contractErr == nil && contract != nil {
		qm, _ := strconv.ParseFloat(contract.QuantoMultiplier, 64)
		if qm > 0 {
			quantoMultiplier = qm
		}
	}

	// 映射终态前将合约张数转换为实际代币数量。
	executedQty := math.Max(0, math.Abs(float64(order.Size))-math.Abs(float64(order.Left))) * quantoMultiplier
	status := "NEW"
	switch order.Status {
	case "finished":
		if executedQty > 0 {
			status = "FILLED" // IOC 可能以部分成交结束；qty 为权威数量。
		} else {
			status = "CANCELED"
		}
	case "open":
		status = "NEW"
	}

	side := "BUY"
	if order.Size < 0 {
		side = "SELL"
	}

	return map[string]any{
		"orderId":     orderID,
		"symbol":      t.revertSymbol(symbol),
		"status":      status,
		"avgPrice":    fillPrice,
		"executedQty": executedQty,
		"side":        side,
		"type":        order.Tif,
		"time":        int64(order.CreateTime * 1000),
		"updateTime":  int64(order.FinishTime * 1000),
		"commission":  totalFee,
	}, nil
}

// GetOpenOrders 获取未成交挂单
func (t *GateTrader) GetOpenOrders(symbol string) ([]types.OpenOrder, error) {
	symbol = t.convertSymbol(symbol)

	opts := &gateapi.ListFuturesOrdersOpts{
		Contract: optional.NewString(symbol),
	}

	orders, _, err := t.client.FuturesApi.ListFuturesOrders(t.ctx, "usdt", "open", opts)
	if err != nil {
		return nil, fmt.Errorf("failed to get open orders: %w", err)
	}

	// 获取 quanto_multiplier 以将合约张数转换为实际数量
	quantoMultiplier := 1.0
	contract, err := t.getContract(symbol)
	if err == nil && contract != nil {
		qm, _ := strconv.ParseFloat(contract.QuantoMultiplier, 64)
		if qm > 0 {
			quantoMultiplier = qm
		}
	}

	var result []types.OpenOrder
	for _, order := range orders {
		price, _ := strconv.ParseFloat(order.Price, 64)

		side := "BUY"
		if order.Size < 0 {
			side = "SELL"
		}

		// 将合约张数转换为实际代币数量
		quantity := math.Abs(float64(order.Size)) * quantoMultiplier

		result = append(result, types.OpenOrder{
			OrderID:  fmt.Sprintf("%d", order.Id),
			Symbol:   t.revertSymbol(order.Contract),
			Side:     side,
			Type:     "LIMIT",
			Price:    price,
			Quantity: quantity,
			Status:   "NEW",
		})
	}

	// 同时获取触发单
	triggerOpts := &gateapi.ListPriceTriggeredOrdersOpts{
		Contract: optional.NewString(symbol),
	}

	triggerOrders, _, err := t.client.FuturesApi.ListPriceTriggeredOrders(t.ctx, "usdt", "open", triggerOpts)
	if err == nil {
		for _, order := range triggerOrders {
			triggerPrice, _ := strconv.ParseFloat(order.Trigger.Price, 64)

			side := "BUY"
			if order.Initial.Size < 0 {
				side = "SELL"
			}

			orderType := "STOP_MARKET"
			if order.Trigger.Rule == 2 {
				orderType = "TAKE_PROFIT_MARKET"
			}

			// 将合约张数转换为实际代币数量
			quantity := math.Abs(float64(order.Initial.Size)) * quantoMultiplier

			result = append(result, types.OpenOrder{
				OrderID:   fmt.Sprintf("%d", order.Id),
				Symbol:    t.revertSymbol(order.Initial.Contract),
				Side:      side,
				Type:      orderType,
				StopPrice: triggerPrice,
				Quantity:  quantity,
				Status:    "NEW",
			})
		}
	}

	return result, nil
}

// Gate IOC 报告可能已终态但只成交请求数量的一部分。
func gateOpenResult(result gateapi.FuturesOrder, symbol string, multiplier float64) (map[string]any, error) {
	if result.Id <= 0 || !(multiplier > 0) || math.IsNaN(multiplier) || math.IsInf(multiplier, 0) {
		return nil, fmt.Errorf("invalid order acknowledgement")
	}
	submittedContracts := math.Abs(float64(result.Size))
	submitted := submittedContracts * multiplier
	if !(submitted > 0) {
		return nil, fmt.Errorf("order has no submitted quantity")
	}
	mapped := map[string]any{
		"orderId":  strconv.FormatInt(result.Id, 10),
		"symbol":   symbol,
		"status":   "NEW",
		"quantity": submitted,
	}
	if result.Status == "open" {
		return mapped, nil
	}
	executedContracts := math.Max(0, submittedContracts-math.Abs(float64(result.Left)))
	executed := executedContracts * multiplier
	if !(executed > 0) {
		return nil, fmt.Errorf("order finished without a fill")
	}
	avg, _ := strconv.ParseFloat(result.FillPrice, 64)
	mapped["status"] = "FILLED"
	mapped["executedQty"] = executed
	mapped["avgPrice"] = avg
	mapped["fillPrice"] = avg
	return mapped, nil
}
