package hyperliquid

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"nofx/logger"
	"nofx/trader/types"
	"strconv"
	"strings"
	"time"

	"github.com/sonirico/go-hyperliquid"
)

// 激进限价模拟市价单：买入略高于、卖出略低于
// 当前价格，使 IOC 限价单立即成交，同时
// 将滑点限制在 1%。
const (
	aggressiveBuyPriceFactor  = 1.01
	aggressiveSellPriceFactor = 0.99
)

func (t *HyperliquidTrader) placeOrder(order hyperliquid.CreateOrderRequest) error {
	ack, err := t.exchange.Order(t.ctx, order, nil)
	if err != nil {
		return err
	}
	if ack.Error != nil {
		return fmt.Errorf("order rejected: %s", *ack.Error)
	}
	if (ack.Filled != nil && ack.Filled.Oid > 0) || (ack.Resting != nil && ack.Resting.Oid > 0) || ack.Waiting != "" {
		return nil
	}
	return fmt.Errorf("order acknowledgement missing exchange order ID")
}

// 市价 IOC 订单可能只成交请求数量的一部分。使用实际
// 成交量，使保护单和记录与交易所实际开出的仓位规模一致。
func openFillResult(symbol string, ack hyperliquid.OrderStatus) (map[string]any, error) {
	if ack.Error != nil {
		return nil, fmt.Errorf("open %s rejected: %s", symbol, *ack.Error)
	}
	if ack.Filled == nil || ack.Filled.Oid <= 0 {
		return nil, fmt.Errorf("open %s has no confirmed fill", symbol)
	}
	qty, err := strconv.ParseFloat(ack.Filled.TotalSz, 64)
	if err != nil || math.IsNaN(qty) || math.IsInf(qty, 0) || !(qty > 0) {
		return nil, fmt.Errorf("open %s invalid executed quantity %q", symbol, ack.Filled.TotalSz)
	}
	avg, err := strconv.ParseFloat(ack.Filled.AvgPx, 64)
	if err != nil || math.IsNaN(avg) || math.IsInf(avg, 0) || avg < 0 {
		return nil, fmt.Errorf("open %s invalid average price %q", symbol, ack.Filled.AvgPx)
	}
	return map[string]any{
		"orderId":     strconv.Itoa(ack.Filled.Oid),
		"symbol":      symbol,
		"status":      "FILLED",
		"executedQty": qty,
		"avgPrice":    avg,
	}, nil
}

// OpenLong 开多头仓位（同时支持加密货币和 xyz dex）
func (t *HyperliquidTrader) OpenLong(symbol string, quantity float64, leverage int) (map[string]any, error) {
	// 先撤销该币种的所有挂单
	if err := t.CancelAllOrders(symbol); err != nil {
		logger.Infof("  ⚠ Failed to cancel old pending orders: %v", err)
	}

	// Hyperliquid 符号格式
	coin := convertSymbolToHyperliquid(symbol)

	// 检查是否为 xyz DEX 资产
	isXyz := strings.HasPrefix(coin, "xyz:")

	// 下单前设置杠杆。Hyperliquid 也支持为 HIP-3/XYZ 永续合约
	// 更新杠杆；跳过此步骤会让复用的账户停留在
	// 之前选择的任意杠杆（例如 20x）。
	if err := t.SetLeverage(symbol, leverage); err != nil {
		if !isXyz {
			return nil, err
		}
		logger.Warnf("  ⚠ Failed to set leverage for xyz dex asset %s: %v", coin, err)
	}

	// 获取当前价格（用于市价单）
	price, err := t.GetMarketPrice(symbol)
	if err != nil {
		return nil, err
	}

	// 价格需要处理为 5 位有效数字
	aggressivePrice := t.roundPriceToSigfigs(price * aggressiveBuyPriceFactor)
	logger.Infof("  💰 Price precision handling: %.8f -> %.8f (5 significant figures)", price*aggressiveBuyPriceFactor, aggressivePrice)

	// 对 xyz dex 资产做不同处理
	if isXyz {
		ack, err := t.placeXyzOrder(coin, true, quantity, aggressivePrice, false)
		if err != nil {
			return nil, fmt.Errorf("failed to open long position on xyz dex: %w", err)
		}
		result, err := openFillResult(symbol, ack)
		if err != nil {
			return nil, fmt.Errorf("failed to confirm long position: %w", err)
		}
		logger.Infof("✓ Long position opened successfully: %s quantity=%v", symbol, result["executedQty"])
		return result, nil
	}

	roundedQuantity := t.roundToSzDecimals(coin, quantity)
	logger.Infof("  📏 Quantity precision handling: %.8f -> %.8f (szDecimals=%d)", quantity, roundedQuantity, t.getSzDecimals(coin))
	order := hyperliquid.CreateOrderRequest{
		Coin:       coin,
		IsBuy:      true,
		Size:       roundedQuantity,
		Price:      aggressivePrice,
		OrderType:  hyperliquid.OrderType{Limit: &hyperliquid.LimitOrderType{Tif: hyperliquid.TifIoc}},
		ReduceOnly: false,
	}
	ack, err := t.exchange.Order(t.ctx, order, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to open long position: %w", err)
	}
	result, err := openFillResult(symbol, ack)
	if err != nil {
		return nil, fmt.Errorf("failed to confirm long position: %w", err)
	}
	logger.Infof("✓ Long position opened successfully: %s quantity=%v", symbol, result["executedQty"])
	return result, nil
}

// OpenShort 开空头仓位（同时支持加密货币和 xyz dex）
func (t *HyperliquidTrader) OpenShort(symbol string, quantity float64, leverage int) (map[string]any, error) {
	// 先撤销该币种的所有挂单
	if err := t.CancelAllOrders(symbol); err != nil {
		logger.Infof("  ⚠ Failed to cancel old pending orders: %v", err)
	}

	// Hyperliquid 符号格式
	coin := convertSymbolToHyperliquid(symbol)

	// 检查是否为 xyz DEX 资产
	isXyz := strings.HasPrefix(coin, "xyz:")

	// 下单前设置杠杆。Hyperliquid 也支持为 HIP-3/XYZ 永续合约
	// 更新杠杆；跳过此步骤会让复用的账户停留在
	// 之前选择的任意杠杆（例如 20x）。
	if err := t.SetLeverage(symbol, leverage); err != nil {
		if !isXyz {
			return nil, err
		}
		logger.Warnf("  ⚠ Failed to set leverage for xyz dex asset %s: %v", coin, err)
	}

	// 获取当前价格
	price, err := t.GetMarketPrice(symbol)
	if err != nil {
		return nil, err
	}

	// 价格需要处理为 5 位有效数字
	aggressivePrice := t.roundPriceToSigfigs(price * aggressiveSellPriceFactor)
	logger.Infof("  💰 Price precision handling: %.8f -> %.8f (5 significant figures)", price*aggressiveSellPriceFactor, aggressivePrice)

	// 对 xyz dex 资产做不同处理
	if isXyz {
		ack, err := t.placeXyzOrder(coin, false, quantity, aggressivePrice, false)
		if err != nil {
			return nil, fmt.Errorf("failed to open short position on xyz dex: %w", err)
		}
		result, err := openFillResult(symbol, ack)
		if err != nil {
			return nil, fmt.Errorf("failed to confirm short position: %w", err)
		}
		logger.Infof("✓ Short position opened successfully: %s quantity=%v", symbol, result["executedQty"])
		return result, nil
	}

	roundedQuantity := t.roundToSzDecimals(coin, quantity)
	logger.Infof("  📏 Quantity precision handling: %.8f -> %.8f (szDecimals=%d)", quantity, roundedQuantity, t.getSzDecimals(coin))
	order := hyperliquid.CreateOrderRequest{
		Coin:       coin,
		IsBuy:      false,
		Size:       roundedQuantity,
		Price:      aggressivePrice,
		OrderType:  hyperliquid.OrderType{Limit: &hyperliquid.LimitOrderType{Tif: hyperliquid.TifIoc}},
		ReduceOnly: false,
	}
	ack, err := t.exchange.Order(t.ctx, order, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to open short position: %w", err)
	}
	result, err := openFillResult(symbol, ack)
	if err != nil {
		return nil, fmt.Errorf("failed to confirm short position: %w", err)
	}
	logger.Infof("✓ Short position opened successfully: %s quantity=%v", symbol, result["executedQty"])
	return result, nil
}

// CloseLong 平多头仓位（同时支持加密货币和 xyz dex）
func (t *HyperliquidTrader) CloseLong(symbol string, quantity float64) (map[string]any, error) {
	// Hyperliquid 符号格式
	coin := convertSymbolToHyperliquid(symbol)
	isXyz := strings.HasPrefix(coin, "xyz:")

	// 如果数量为 0，则获取当前仓位数量
	if quantity == 0 {
		positions, err := t.GetPositions()
		if err != nil {
			return nil, err
		}

		// 对于 xyz dex，还检查带 xyz: 前缀的 symbol
		searchSymbol := symbol
		if isXyz {
			searchSymbol = coin // 使用 xyz:SYMBOL 格式进行比较
		}

		for _, pos := range positions {
			posSymbol := pos["symbol"].(string)
			if (posSymbol == symbol || posSymbol == searchSymbol) && pos["side"] == "long" {
				quantity = pos["positionAmt"].(float64)
				break
			}
		}

		if quantity == 0 {
			return nil, fmt.Errorf("no long position found for %s", symbol)
		}
	}

	// 获取当前价格
	price, err := t.GetMarketPrice(symbol)
	if err != nil {
		return nil, err
	}

	// 价格需要处理为 5 位有效数字
	aggressivePrice := t.roundPriceToSigfigs(price * aggressiveSellPriceFactor)
	logger.Infof("  💰 Price precision handling: %.8f -> %.8f (5 significant figures)", price*aggressiveSellPriceFactor, aggressivePrice)

	return t.submitClose(symbol, coin, false, quantity, aggressivePrice, isXyz)
}

// CloseShort 平空头仓位（同时支持加密货币和 xyz dex）
func (t *HyperliquidTrader) CloseShort(symbol string, quantity float64) (map[string]any, error) {
	// Hyperliquid 符号格式
	coin := convertSymbolToHyperliquid(symbol)
	isXyz := strings.HasPrefix(coin, "xyz:")

	// 如果数量为 0，则获取当前仓位数量
	if quantity == 0 {
		positions, err := t.GetPositions()
		if err != nil {
			return nil, err
		}

		// 对于 xyz dex，还检查带 xyz: 前缀的 symbol
		searchSymbol := symbol
		if isXyz {
			searchSymbol = coin
		}

		for _, pos := range positions {
			posSymbol := pos["symbol"].(string)
			if (posSymbol == symbol || posSymbol == searchSymbol) && pos["side"] == "short" {
				quantity = pos["positionAmt"].(float64)
				break
			}
		}

		if quantity == 0 {
			return nil, fmt.Errorf("no short position found for %s", symbol)
		}
	}

	// 获取当前价格
	price, err := t.GetMarketPrice(symbol)
	if err != nil {
		return nil, err
	}

	// 价格需要处理为 5 位有效数字
	aggressivePrice := t.roundPriceToSigfigs(price * aggressiveBuyPriceFactor)
	logger.Infof("  💰 Price precision handling: %.8f -> %.8f (5 significant figures)", price*aggressiveBuyPriceFactor, aggressivePrice)

	return t.submitClose(symbol, coin, true, quantity, aggressivePrice, isXyz)
}

// 保留交易所订单 ID 和准确 IOC 成交量，用于网格对账。
func (t *HyperliquidTrader) submitClose(symbol, coin string, buy bool, quantity, price float64, xyz bool) (map[string]any, error) {
	var ack hyperliquid.OrderStatus
	var err error
	if xyz {
		ack, err = t.placeXyzOrder(coin, buy, quantity, price, true)
	} else {
		quantity = t.roundToSzDecimals(coin, quantity)
		order := hyperliquid.CreateOrderRequest{Coin: coin, IsBuy: buy, Size: quantity, Price: price, ReduceOnly: true,
			OrderType: hyperliquid.OrderType{Limit: &hyperliquid.LimitOrderType{Tif: hyperliquid.TifIoc}}}
		ack, err = t.exchange.Order(t.ctx, order, nil)
	}
	if err != nil {
		return nil, fmt.Errorf("close %s: %w", symbol, err)
	}
	result, err := closeResult(symbol, quantity, ack)
	if err != nil {
		return nil, err
	}
	// 保持现有保护单有效：关闭一个网格价位不得撤销
	// 保护剩余敞口的订单。下一次开仓会清理旧订单。
	return result, nil
}

func closeResult(symbol string, quantity float64, ack hyperliquid.OrderStatus) (map[string]any, error) {
	fill, err := gridLimitResult(&types.LimitOrderRequest{Symbol: symbol}, 0, quantity, ack)
	if err != nil {
		return nil, err
	}
	return map[string]any{"orderId": fill.OrderID, "status": fill.Status, "symbol": symbol, "avgPrice": fill.AvgPrice, "executedQty": fill.ExecutedQty}, nil
}

// CancelStopLossOrders 仅撤销止损单（Hyperliquid 无法区分止损与止盈，因此撤销全部）
func (t *HyperliquidTrader) CancelStopLossOrders(symbol string) error {
	// Hyperliquid SDK 的 OpenOrder 结构不暴露 trigger 字段
	// 无法区分止损单和止盈单，因此撤销该币种的所有挂单
	logger.Infof("  ⚠️ Hyperliquid cannot distinguish stop loss/take profit orders, will cancel all pending orders")
	return t.CancelStopOrders(symbol)
}

// CancelTakeProfitOrders 仅撤销止盈单（Hyperliquid 无法区分止损与止盈，因此撤销全部）
func (t *HyperliquidTrader) CancelTakeProfitOrders(symbol string) error {
	// Hyperliquid SDK 的 OpenOrder 结构不暴露 trigger 字段
	// 无法区分止损单和止盈单，因此撤销该币种的所有挂单
	logger.Infof("  ⚠️ Hyperliquid cannot distinguish stop loss/take profit orders, will cancel all pending orders")
	return t.CancelStopOrders(symbol)
}

// CancelAllOrders 撤销该币种的所有挂单
func (t *HyperliquidTrader) CancelAllOrders(symbol string) error {
	coin := convertSymbolToHyperliquid(symbol)

	// 检查是否为 xyz DEX 资产
	isXyz := strings.HasPrefix(coin, "xyz:")

	if isXyz {
		// xyz dex 订单 —— 使用直接 API 调用
		return t.cancelXyzOrders(coin)
	}

	// 标准加密资产订单
	openOrders, err := t.exchange.Info().OpenOrders(t.ctx, t.walletAddr)
	if err != nil {
		return fmt.Errorf("failed to get pending orders: %w", err)
	}

	// 撤销该币种的所有挂单
	for _, order := range openOrders {
		if order.Coin == coin {
			_, err := t.exchange.Cancel(t.ctx, coin, order.Oid)
			if err != nil {
				logger.Infof("  ⚠ Failed to cancel order (oid=%d): %v", order.Oid, err)
			}
		}
	}

	logger.Infof("  ✓ Cancelled all pending orders for %s", symbol)
	return nil
}

// CancelStopOrders 撤销该币种的止盈/止损单（用于调整 TP/SL 位置）
func (t *HyperliquidTrader) CancelStopOrders(symbol string) error {
	coin := convertSymbolToHyperliquid(symbol)

	// 检查是否为 xyz DEX 资产
	isXyz := strings.HasPrefix(coin, "xyz:")

	if isXyz {
		// xyz dex 订单 —— 使用直接 API 调用
		return t.cancelXyzOrders(coin)
	}

	// 获取标准加密资产的所有挂单
	openOrders, err := t.exchange.Info().OpenOrders(t.ctx, t.walletAddr)
	if err != nil {
		return fmt.Errorf("failed to get pending orders: %w", err)
	}

	// 注意：Hyperliquid SDK 的 OpenOrder 结构不暴露 trigger 字段
	// 因此临时撤销该币种的所有挂单（包括 TP/SL 单）
	// 这是安全的，因为设置新 TP/SL 前应清理所有旧订单
	canceledCount := 0
	for _, order := range openOrders {
		if order.Coin == coin {
			_, err := t.exchange.Cancel(t.ctx, coin, order.Oid)
			if err != nil {
				logger.Infof("  ⚠ Failed to cancel order (oid=%d): %v", order.Oid, err)
				continue
			}
			canceledCount++
		}
	}

	if canceledCount == 0 {
		logger.Infof("  ℹ No pending orders to cancel for %s", symbol)
	} else {
		logger.Infof("  ✓ Cancelled %d pending orders for %s (including TP/SL orders)", canceledCount, symbol)
	}

	return nil
}

// cancelXyzOrders 撤销 xyz dex 资产（股票、外汇、商品）的所有挂单
func (t *HyperliquidTrader) cancelXyzOrders(coin string) error {
	// 查询 xyz dex 挂单
	reqBody := map[string]any{
		"type": "openOrders",
		"user": t.walletAddr,
		"dex":  "xyz",
	}

	jsonBody, err := json.Marshal(reqBody)
	if err != nil {
		return fmt.Errorf("failed to marshal request: %w", err)
	}

	apiURL := "https://api.hyperliquid.xyz/info"

	req, err := http.NewRequestWithContext(t.ctx, "POST", apiURL, bytes.NewBuffer(jsonBody))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("failed to execute request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("failed to read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("xyz dex openOrders API error (status %d): %s", resp.StatusCode, string(body))
	}

	// 解析挂单
	var openOrders []struct {
		Coin string `json:"coin"`
		Oid  int64  `json:"oid"`
	}
	if err := json.Unmarshal(body, &openOrders); err != nil {
		return fmt.Errorf("failed to parse open orders: %w", err)
	}

	// 筛选该币种的订单并撤销
	canceledCount := 0
	for _, order := range openOrders {
		if order.Coin == coin {
			if err := t.cancelXyzOrder(order.Oid); err != nil {
				logger.Infof("  ⚠ Failed to cancel xyz dex order (oid=%d): %v", order.Oid, err)
				continue
			}
			canceledCount++
		}
	}

	if canceledCount == 0 {
		logger.Infof("  ℹ No pending xyz dex orders to cancel for %s", coin)
	} else {
		logger.Infof("  ✓ Cancelled %d xyz dex orders for %s", canceledCount, coin)
	}

	return nil
}

// cancelXyzOrder 按 oid 撤销单个 xyz dex 订单
func (t *HyperliquidTrader) cancelXyzOrder(oid int64) error {
	// 获取此订单的资产索引（cancel 操作需要）
	// 对于撤单，我们使用 oid 构造 cancel action

	action := map[string]any{
		"type": "cancel",
		"cancels": []map[string]any{
			{
				"a": oid, // xyz dex 按 oid 撤单不需要资产索引
				"o": oid,
			},
		},
	}

	// 对操作签名
	nonce := time.Now().UnixMilli()
	isMainnet := !t.isTestnet
	vaultAddress := ""

	sig, err := hyperliquid.SignL1Action(t.privateKey, action, vaultAddress, nonce, nil, isMainnet)
	if err != nil {
		return fmt.Errorf("failed to sign cancel action: %w", err)
	}

	payload := map[string]any{
		"action":    action,
		"nonce":     nonce,
		"signature": sig,
	}

	apiURL := hyperliquid.MainnetAPIURL
	if t.isTestnet {
		apiURL = hyperliquid.TestnetAPIURL
	}

	jsonData, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal payload: %w", err)
	}

	req, err := http.NewRequestWithContext(t.ctx, http.MethodPost, apiURL+"/exchange", bytes.NewBuffer(jsonData))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("failed to read response: %w", err)
	}

	// 检查响应
	var result struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return fmt.Errorf("failed to parse response: %w", err)
	}

	if result.Status != "ok" {
		return fmt.Errorf("cancel failed: %s", string(body))
	}

	return nil
}

// floatToWireStr 将浮点数转换为线协议字符串（8 位小数，去掉尾随零）
// 与 SDK 的 floatToWire 函数一致
func floatToWireStr(x float64) string {
	// 格式化为 8 位小数
	result := fmt.Sprintf("%.8f", x)
	// 去除尾随零
	result = strings.TrimRight(result, "0")
	// 如果不再有小数则去掉尾随小数点
	result = strings.TrimRight(result, ".")
	return result
}

// placeXyzOrder 在 xyz dex（股票、外汇、商品）下单
// 注意：xyz dex 订单使用构建者部署的永续合约，需要不同处理
// xyz dex 资产索引从 10000 开始（10000 + meta_index）
// 此实现绕过 SDK 的 NameToAsset 查找，直接构造订单
func (t *HyperliquidTrader) placeXyzOrder(coin string, isBuy bool, size float64, price float64, reduceOnly bool) (hyperliquid.OrderStatus, error) {
	// 如果未缓存则获取 xyz meta
	t.xyzMetaMutex.RLock()
	hasMeta := t.xyzMeta != nil
	t.xyzMetaMutex.RUnlock()

	if !hasMeta {
		if err := t.fetchXyzMeta(); err != nil {
			return hyperliquid.OrderStatus{}, fmt.Errorf("failed to fetch xyz meta: %w", err)
		}
	}

	// 从 xyz meta 获取资产索引（返回从 0 开始的索引）
	metaIndex := t.getXyzAssetIndex(coin)
	if metaIndex < 0 {
		return hyperliquid.OrderStatus{}, fmt.Errorf("xyz asset %s not found in meta", coin)
	}

	// HIP-3 perp dex 资产索引公式：100000 + perp_dex_index * 10000 + index_in_meta
	// xyz dex 位于 perp_dex_index = 1（已通过 perpDexs API 验证：[null, {name:"xyz",...}]）
	// 因此 xyz 资产索引 = 100000 + 1 * 10000 + metaIndex = 110000 + metaIndex
	const xyzPerpDexIndex = 1
	assetIndex := 100000 + xyzPerpDexIndex*10000 + metaIndex

	// 将数量舍入到正确精度
	szDecimals := t.getXyzSzDecimals(coin)
	multiplier := 1.0
	for range szDecimals {
		multiplier *= 10.0
	}
	roundedSize := float64(int(size*multiplier+0.5)) / multiplier

	// 将价格四舍五入到 5 位有效数字
	roundedPrice := t.roundPriceToSigfigs(price)

	logger.Infof("📝 Placing xyz dex order (direct): %s %s size=%.4f price=%.4f metaIndex=%d assetIndex=%d (formula: 100000 + 1*10000 + %d) reduceOnly=%v",
		map[bool]string{true: "BUY", false: "SELL"}[isBuy],
		coin, roundedSize, roundedPrice, metaIndex, assetIndex, metaIndex, reduceOnly)

	// 直接使用正确资产索引构造 OrderWire（绕过 SDK 的 NameToAsset）
	orderWire := hyperliquid.OrderWire{
		Asset:      assetIndex,
		IsBuy:      isBuy,
		LimitPx:    floatToWireStr(roundedPrice),
		Size:       floatToWireStr(roundedSize),
		ReduceOnly: reduceOnly,
		OrderType: hyperliquid.OrderWireType{
			Limit: &hyperliquid.OrderWireTypeLimit{
				Tif: hyperliquid.TifIoc,
			},
		},
	}

	// 创建 OrderAction
	action := hyperliquid.OrderAction{
		Type:     "order",
		Orders:   []hyperliquid.OrderWire{orderWire},
		Grouping: hyperliquid.NewOrderGroupingNA(),
	}

	// 对操作签名
	nonce := time.Now().UnixMilli()
	isMainnet := !t.isTestnet
	vaultAddress := "" // 个人账户不使用 vault

	sig, err := hyperliquid.SignL1Action(t.privateKey, action, vaultAddress, nonce, nil, isMainnet)
	if err != nil {
		return hyperliquid.OrderStatus{}, fmt.Errorf("failed to sign xyz dex order: %w", err)
	}

	// 为 /exchange 端点构造载荷
	payload := map[string]any{
		"action":    action,
		"nonce":     nonce,
		"signature": sig,
	}

	// 确定 API URL
	apiURL := hyperliquid.MainnetAPIURL
	if t.isTestnet {
		apiURL = hyperliquid.TestnetAPIURL
	}

	// POST 到 /exchange
	jsonData, err := json.Marshal(payload)
	if err != nil {
		return hyperliquid.OrderStatus{}, fmt.Errorf("failed to marshal payload: %w", err)
	}

	logger.Infof("📤 Sending xyz dex order to %s/exchange", apiURL)

	req, err := http.NewRequestWithContext(t.ctx, http.MethodPost, apiURL+"/exchange", bytes.NewBuffer(jsonData))
	if err != nil {
		return hyperliquid.OrderStatus{}, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return hyperliquid.OrderStatus{}, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return hyperliquid.OrderStatus{}, fmt.Errorf("failed to read response body: %w", err)
	}

	var result struct {
		Status   string `json:"status"`
		Response struct {
			Data struct {
				Statuses []hyperliquid.OrderStatus `json:"statuses"`
			} `json:"data"`
		} `json:"response"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return hyperliquid.OrderStatus{}, fmt.Errorf("parse xyz dex order: %w", err)
	}
	if result.Status != "ok" || len(result.Response.Data.Statuses) != 1 {
		return hyperliquid.OrderStatus{}, fmt.Errorf("xyz dex order not confirmed: %s", result.Status)
	}
	ack := result.Response.Data.Statuses[0]
	if ack.Error != nil {
		return ack, fmt.Errorf("xyz dex order error for %s: %s", coin, *ack.Error)
	}
	return ack, nil
}

// placeXyzTriggerOrder 在 xyz dex 下触发单（止损/止盈）
// tpsl："sl" 为止损，"tp" 为止盈
func (t *HyperliquidTrader) placeXyzTriggerOrder(coin string, isBuy bool, size float64, triggerPrice float64, tpsl string) error {
	// 如果未缓存则获取 xyz meta
	t.xyzMetaMutex.RLock()
	hasMeta := t.xyzMeta != nil
	t.xyzMetaMutex.RUnlock()

	if !hasMeta {
		if err := t.fetchXyzMeta(); err != nil {
			return fmt.Errorf("failed to fetch xyz meta: %w", err)
		}
	}

	// 从 xyz meta 获取资产索引（返回从 0 开始的索引）
	metaIndex := t.getXyzAssetIndex(coin)
	if metaIndex < 0 {
		return fmt.Errorf("xyz asset %s not found in meta", coin)
	}

	// HIP-3 perp dex 资产索引公式：100000 + perp_dex_index * 10000 + index_in_meta
	// xyz dex 位于 perp_dex_index = 1
	const xyzPerpDexIndex = 1
	assetIndex := 100000 + xyzPerpDexIndex*10000 + metaIndex

	// 将数量舍入到正确精度
	szDecimals := t.getXyzSzDecimals(coin)
	multiplier := 1.0
	for range szDecimals {
		multiplier *= 10.0
	}
	roundedSize := float64(int(size*multiplier+0.5)) / multiplier

	// 将价格四舍五入到 5 位有效数字
	roundedPrice := t.roundPriceToSigfigs(triggerPrice)

	logger.Infof("📝 Placing xyz dex %s order: %s %s size=%.4f triggerPrice=%.4f assetIndex=%d",
		tpsl,
		map[bool]string{true: "BUY", false: "SELL"}[isBuy],
		coin, roundedSize, roundedPrice, assetIndex)

	// 构造带止损/止盈触发类型的 OrderWire
	orderWire := hyperliquid.OrderWire{
		Asset:      assetIndex,
		IsBuy:      isBuy,
		LimitPx:    floatToWireStr(roundedPrice),
		Size:       floatToWireStr(roundedSize),
		ReduceOnly: true, // TP/SL 订单始终为只减仓
		OrderType: hyperliquid.OrderWireType{
			Trigger: &hyperliquid.OrderWireTypeTrigger{
				TriggerPx: floatToWireStr(roundedPrice),
				IsMarket:  true,
				Tpsl:      hyperliquid.Tpsl(tpsl), // "sl" 或 "tp" —— 将字符串转换为 Tpsl 类型
			},
		},
	}

	// 创建 OrderAction
	action := hyperliquid.OrderAction{
		Type:     "order",
		Orders:   []hyperliquid.OrderWire{orderWire},
		Grouping: hyperliquid.NewOrderGroupingNA(),
	}

	// 对操作签名
	nonce := time.Now().UnixMilli()
	isMainnet := !t.isTestnet
	vaultAddress := ""

	sig, err := hyperliquid.SignL1Action(t.privateKey, action, vaultAddress, nonce, nil, isMainnet)
	if err != nil {
		return fmt.Errorf("failed to sign xyz dex trigger order: %w", err)
	}

	// 为 /exchange 端点构造载荷
	payload := map[string]any{
		"action":    action,
		"nonce":     nonce,
		"signature": sig,
	}

	// 确定 API URL
	apiURL := hyperliquid.MainnetAPIURL
	if t.isTestnet {
		apiURL = hyperliquid.TestnetAPIURL
	}

	// POST 到 /exchange
	jsonData, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal payload: %w", err)
	}

	logger.Infof("📤 Sending xyz dex %s order to %s/exchange", tpsl, apiURL)

	req, err := http.NewRequestWithContext(t.ctx, http.MethodPost, apiURL+"/exchange", bytes.NewBuffer(jsonData))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("failed to read response body: %w", err)
	}

	// 解析响应
	var result struct {
		Status   string `json:"status"`
		Response struct {
			Type string `json:"type"`
			Data struct {
				Statuses []struct {
					Resting *struct {
						Oid int64 `json:"oid"`
					} `json:"resting,omitempty"`
					Error *string `json:"error,omitempty"`
				} `json:"statuses"`
			} `json:"data"`
		} `json:"response"`
	}

	if err := json.Unmarshal(body, &result); err != nil {
		logger.Infof("⚠️  Failed to parse response, raw body: %s", string(body))
		return fmt.Errorf("xyz dex %s order failed, status=%d, body=%s", tpsl, resp.StatusCode, string(body))
	}

	// 检查响应中的错误
	if result.Status != "ok" {
		return fmt.Errorf("xyz dex %s order failed: status=%s, body=%s", tpsl, result.Status, string(body))
	}

	// 检查订单状态
	if len(result.Response.Data.Statuses) > 0 {
		status := result.Response.Data.Statuses[0]
		if status.Error != nil {
			return fmt.Errorf("xyz dex %s order error: %s", tpsl, *status.Error)
		}
		if status.Resting != nil {
			logger.Infof("✅ xyz dex %s order placed: oid=%d", tpsl, status.Resting.Oid)
		}
	}

	logger.Infof("✅ xyz dex %s order placed successfully: %s", tpsl, coin)
	return nil
}

// SetStopLoss 设置止损单
func (t *HyperliquidTrader) SetStopLoss(symbol string, positionSide string, quantity, stopPrice float64) error {
	coin := convertSymbolToHyperliquid(symbol)

	isBuy := positionSide == "SHORT" // 空头止损 = 买入，多头止损 = 卖出

	// 价格需要处理为 5 位有效数字
	roundedStopPrice := t.roundPriceToSigfigs(stopPrice)

	// 检查是否为 xyz dex 资产（股票、外汇、商品）
	isXyz := strings.HasPrefix(coin, "xyz:")

	if isXyz {
		// xyz dex 止损单 —— 类似 placeXyzOrder 使用直接 API 调用
		if err := t.placeXyzTriggerOrder(coin, isBuy, quantity, roundedStopPrice, "sl"); err != nil {
			return fmt.Errorf("failed to set xyz dex stop loss: %w", err)
		}
	} else {
		// 标准加密资产止损单
		// 按币种精度要求舍入数量
		roundedQuantity := t.roundToSzDecimals(coin, quantity)

		// 创建止损单（触发单）
		order := hyperliquid.CreateOrderRequest{
			Coin:  coin,
			IsBuy: isBuy,
			Size:  roundedQuantity,  // 使用舍入后的数量
			Price: roundedStopPrice, // 使用处理后的价格
			OrderType: hyperliquid.OrderType{
				Trigger: &hyperliquid.TriggerOrderType{
					TriggerPx: roundedStopPrice,
					IsMarket:  true,
					Tpsl:      "sl", // 止损
				},
			},
			ReduceOnly: true,
		}

		err := t.placeOrder(order)
		if err != nil {
			return fmt.Errorf("failed to set stop loss: %w", err)
		}
	}

	logger.Infof("  Stop loss price set: %.4f", roundedStopPrice)
	return nil
}

// SetTakeProfit 设置止盈单
func (t *HyperliquidTrader) SetTakeProfit(symbol string, positionSide string, quantity, takeProfitPrice float64) error {
	coin := convertSymbolToHyperliquid(symbol)

	isBuy := positionSide == "SHORT" // 空头止盈 = 买入，多头止盈 = 卖出

	// 价格需要处理为 5 位有效数字
	roundedTakeProfitPrice := t.roundPriceToSigfigs(takeProfitPrice)

	// 检查是否为 xyz dex 资产（股票、外汇、商品）
	isXyz := strings.HasPrefix(coin, "xyz:")

	if isXyz {
		// xyz dex 止盈单 —— 类似 placeXyzOrder 使用直接 API 调用
		if err := t.placeXyzTriggerOrder(coin, isBuy, quantity, roundedTakeProfitPrice, "tp"); err != nil {
			return fmt.Errorf("failed to set xyz dex take profit: %w", err)
		}
	} else {
		// 标准加密资产止盈单
		// 按币种精度要求舍入数量
		roundedQuantity := t.roundToSzDecimals(coin, quantity)

		// 创建止盈单（触发单）
		order := hyperliquid.CreateOrderRequest{
			Coin:  coin,
			IsBuy: isBuy,
			Size:  roundedQuantity,        // 使用舍入后的数量
			Price: roundedTakeProfitPrice, // 使用处理后的价格
			OrderType: hyperliquid.OrderType{
				Trigger: &hyperliquid.TriggerOrderType{
					TriggerPx: roundedTakeProfitPrice,
					IsMarket:  true,
					Tpsl:      "tp", // 止盈
				},
			},
			ReduceOnly: true,
		}

		err := t.placeOrder(order)
		if err != nil {
			return fmt.Errorf("failed to set take profit: %w", err)
		}
	}

	logger.Infof("  Take profit price set: %.4f", roundedTakeProfitPrice)
	return nil
}

// PlaceLimitOrder 为网格交易提交限价单
// 实现 GridTrader 接口
func (t *HyperliquidTrader) PlaceLimitOrder(req *types.LimitOrderRequest) (*types.LimitOrderResult, error) {
	coin := convertSymbolToHyperliquid(req.Symbol)

	// 如指定则设置杠杆。
	isXyz := strings.HasPrefix(coin, "xyz:")
	if req.Leverage > 0 {
		if err := t.SetLeverage(req.Symbol, req.Leverage); err != nil {
			if !isXyz {
				logger.Warnf("[Hyperliquid] Failed to set leverage: %v", err)
			} else {
				logger.Warnf("[Hyperliquid] Failed to set xyz leverage for %s: %v", coin, err)
			}
		}
	}

	// 将数量舍入到允许的小数位
	roundedQuantity := t.roundToSzDecimals(coin, req.Quantity)

	// 将价格四舍五入到 5 位有效数字
	roundedPrice := t.roundPriceToSigfigs(req.Price)

	// 判断买入或卖出
	isBuy := req.Side == "BUY"

	logger.Infof("[Hyperliquid] PlaceLimitOrder: %s %s @ %.4f, qty=%.4f", coin, req.Side, roundedPrice, roundedQuantity)

	order := hyperliquid.CreateOrderRequest{
		Coin:  coin,
		IsBuy: isBuy,
		Size:  roundedQuantity,
		Price: roundedPrice,
		OrderType: hyperliquid.OrderType{
			Limit: &hyperliquid.LimitOrderType{
				Tif: hyperliquid.TifGtc, // 网格订单使用 Good Till Cancel
			},
		},
		ReduceOnly: req.ReduceOnly,
	}

	ack, err := t.exchange.Order(t.ctx, order, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to place limit order: %w", err)
	}
	return gridLimitResult(req, roundedPrice, roundedQuantity, ack)
}

func gridLimitResult(req *types.LimitOrderRequest, price, quantity float64, ack hyperliquid.OrderStatus) (*types.LimitOrderResult, error) {
	result := &types.LimitOrderResult{ClientID: req.ClientID, Symbol: req.Symbol, Side: req.Side, PositionSide: req.PositionSide, Price: price, Quantity: quantity}
	switch {
	case ack.Error != nil:
		return nil, fmt.Errorf("limit order rejected: %s", *ack.Error)
	case ack.Resting != nil && ack.Resting.Oid > 0:
		result.OrderID = strconv.FormatInt(ack.Resting.Oid, 10)
		result.Status = "NEW"
	case ack.Filled != nil && ack.Filled.Oid > 0:
		result.OrderID = strconv.Itoa(ack.Filled.Oid)
		result.Status = "FILLED"
		qty, err := strconv.ParseFloat(ack.Filled.TotalSz, 64)
		if err != nil || !(qty > 0 && qty <= quantity) {
			return nil, fmt.Errorf("order %s invalid fill size", result.OrderID)
		}
		result.ExecutedQty = qty
		result.AvgPrice, _ = strconv.ParseFloat(ack.Filled.AvgPx, 64)
	default:
		return nil, fmt.Errorf("limit order missing exchange order ID; reconcile before retrying")
	}
	return result, nil
}

// CancelOrder 按订单 ID 撤销指定订单
// 实现 GridTrader 接口
func (t *HyperliquidTrader) CancelOrder(symbol, orderID string) error {
	coin := convertSymbolToHyperliquid(symbol)

	// 解析订单 ID
	oid, err := strconv.ParseInt(orderID, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid order ID: %w", err)
	}

	_, err = t.exchange.Cancel(t.ctx, coin, oid)
	if err != nil {
		return fmt.Errorf("failed to cancel order: %w", err)
	}

	logger.Infof("✓ [Hyperliquid] Order cancelled: %s %s", symbol, orderID)
	return nil
}
