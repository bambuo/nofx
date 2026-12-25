package hyperliquid

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	tradingdomain "nofx/domain/trading"
	"nofx/logger"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"github.com/sonirico/go-hyperliquid"
)

// 激进限价模拟市价单：买入略高于、卖出略低于当前价，同时将滑点限制在 1%。
const (
	aggressiveBuyPriceFactor  = 1.01
	aggressiveSellPriceFactor = 0.99
)

type hyperliquidInfoRequest struct {
	Type string `json:"type"`
	User string `json:"user,omitempty"`
	Dex  string `json:"dex,omitempty"`
}

type hyperliquidExchangePayload struct {
	Action    any                         `json:"action"`
	Nonce     int64                       `json:"nonce"`
	Signature hyperliquid.SignatureResult `json:"signature"`
}

// openFillResult 将开仓回执转换为规范订单回执。市价 IOC 订单可能只成交请求数量的一部分。
func openFillResult(base tradingdomain.OrderReport, ack hyperliquid.OrderStatus) (tradingdomain.OrderReport, error) {
	if ack.Error != nil {
		return base, fmt.Errorf("open %s rejected: %s", base.Instrument.Symbol, *ack.Error)
	}
	if ack.Filled == nil || ack.Filled.Oid <= 0 {
		return base, fmt.Errorf("open %s has no confirmed fill", base.Instrument.Symbol)
	}
	qty, err := decimal.NewFromString(strings.TrimSpace(ack.Filled.TotalSz))
	if err != nil || !qty.IsPositive() {
		return base, fmt.Errorf("open %s invalid executed quantity %q", base.Instrument.Symbol, ack.Filled.TotalSz)
	}
	avg, err := decimal.NewFromString(strings.TrimSpace(ack.Filled.AvgPx))
	if err != nil || avg.IsNegative() {
		return base, fmt.Errorf("open %s invalid average price %q", base.Instrument.Symbol, ack.Filled.AvgPx)
	}
	report := base
	report.VenueOrderID = strconv.FormatInt(int64(ack.Filled.Oid), 10)
	report.State = tradingdomain.OrderFilled
	report.FilledQuantity, _ = tradingdomain.NewQuantity(qty)
	if avg.IsPositive() {
		report.AverageFillPrice, _ = tradingdomain.NewPrice(avg)
	}
	report.ObservedAt = time.Now().UTC()
	return report, nil
}

// orderAcknowledgementReport 将普通限价、平仓或保护单回执转换为规范订单回执。
func orderAcknowledgementReport(base tradingdomain.OrderReport, ack hyperliquid.OrderStatus, submitted tradingdomain.Quantity) (tradingdomain.OrderReport, error) {
	if ack.Error != nil {
		return base, fmt.Errorf("order rejected: %s", *ack.Error)
	}
	report := base
	report.RequestedQuantity = submitted
	report.ObservedAt = time.Now().UTC()
	switch {
	case ack.Resting != nil && ack.Resting.Oid > 0:
		report.VenueOrderID = strconv.FormatInt(ack.Resting.Oid, 10)
		report.State = tradingdomain.OrderOpen
		return report, nil
	case ack.Filled != nil && ack.Filled.Oid > 0:
		report.VenueOrderID = strconv.FormatInt(int64(ack.Filled.Oid), 10)
		qty, err := decimal.NewFromString(strings.TrimSpace(ack.Filled.TotalSz))
		if err != nil || !qty.IsPositive() || qty.GreaterThan(submitted.Decimal()) {
			return base, fmt.Errorf("order %s invalid fill size", report.VenueOrderID)
		}
		avg, err := decimal.NewFromString(strings.TrimSpace(ack.Filled.AvgPx))
		if err != nil || avg.IsNegative() {
			return base, fmt.Errorf("order %s invalid average price", report.VenueOrderID)
		}
		report.State = tradingdomain.OrderFilled
		report.FilledQuantity, _ = tradingdomain.NewQuantity(qty)
		if avg.IsPositive() {
			report.AverageFillPrice, _ = tradingdomain.NewPrice(avg)
		}
		return report, nil
	case ack.Waiting != "":
		report.State = tradingdomain.OrderPendingConfirmation
		return report, nil
	default:
		return base, fmt.Errorf("order missing exchange order ID; reconcile before retrying")
	}
}

// SubmitOrder 提交市价或限价订单。
func (t *HyperliquidTrader) SubmitOrder(ctx context.Context, intent tradingdomain.OrderIntent) (tradingdomain.OrderReport, error) {
	base := tradingdomain.OrderReport{
		ClientOrderID: intent.ClientOrderID, Instrument: intent.Instrument, Effect: intent.Effect,
		PositionSide: intent.PositionSide, Side: intent.Side, State: tradingdomain.OrderUnknown,
		RequestedQuantity: intent.Quantity, LimitPrice: intent.Price,
		Commission: tradingdomain.ZeroMoney("USDC"), ObservedAt: time.Now().UTC(),
	}
	if intent.Type != tradingdomain.OrderTypeMarket && intent.Type != tradingdomain.OrderTypeLimit {
		return base, fmt.Errorf("Hyperliquid typed venue supports market and limit orders only, got %s", intent.Type)
	}
	if !intent.Side.Valid() {
		return base, fmt.Errorf("invalid order side %q", intent.Side)
	}
	if intent.Effect == tradingdomain.EffectProtect {
		return base, fmt.Errorf("protective orders must use SubmitProtection")
	}
	coin := convertSymbolToHyperliquid(intent.Instrument.Symbol)
	isXyz := strings.HasPrefix(coin, "xyz:")
	if intent.Type == tradingdomain.OrderTypeMarket && intent.Effect == tradingdomain.EffectOpen {
		if err := t.CancelOrders(ctx, tradingdomain.CancelOrderRequest{Scope: tradingdomain.CancelAll, Instrument: intent.Instrument}); err != nil {
			logger.Infof("  ⚠ 撤销旧挂单失败：%v", err)
		}
	}
	if intent.Leverage > 0 {
		if err := t.SetLeverage(ctx, intent.Instrument, intent.Leverage); err != nil {
			if intent.Type == tradingdomain.OrderTypeMarket && !isXyz {
				return base, err
			}
			logger.Warnf("  ⚠ 为 %s 设置杠杆失败：%v", coin, err)
		}
	}
	quantity := intent.Quantity
	if intent.Type == tradingdomain.OrderTypeMarket && intent.Effect == tradingdomain.EffectClose && (intent.CloseAll || quantity.IsZero()) {
		positions, err := t.Positions(ctx)
		if err != nil {
			return base, err
		}
		found := false
		for _, pos := range positions {
			if convertSymbolToHyperliquid(pos.Instrument.Symbol) == coin && pos.Side == intent.PositionSide {
				quantity = pos.Quantity
				found = true
				break
			}
		}
		if !found || quantity.IsZero() {
			return base, fmt.Errorf("no %s position found for %s", intent.PositionSide, intent.Instrument.Symbol)
		}
	}
	if quantity.IsZero() {
		return base, fmt.Errorf("order quantity must be greater than zero")
	}
	formatted, err := t.FormatQuantity(ctx, intent.Instrument, quantity)
	if err != nil {
		return base, err
	}
	if !formatted.Value.IsPositive() {
		return base, fmt.Errorf("formatted quantity %q is not positive", formatted.Text)
	}
	submittedQuantity, err := tradingdomain.NewQuantity(formatted.Value)
	if err != nil {
		return base, err
	}
	isBuy := intent.Side == tradingdomain.OrderBuy
	var price float64
	var orderType hyperliquid.OrderType
	if intent.Type == tradingdomain.OrderTypeMarket {
		marketPrice, err := t.MarketPrice(ctx, intent.Instrument)
		if err != nil {
			return base, err
		}
		factor := aggressiveBuyPriceFactor
		if !isBuy {
			factor = aggressiveSellPriceFactor
		}
		price = t.roundPriceToSigfigs(marketPrice.Decimal().InexactFloat64() * factor)
		orderType = hyperliquid.OrderType{Limit: &hyperliquid.LimitOrderType{Tif: hyperliquid.TifIoc}}
	} else {
		if !intent.Price.IsPositive() {
			return base, fmt.Errorf("limit order requires positive price")
		}
		price = t.roundPriceToSigfigs(intent.Price.Decimal().InexactFloat64())
		tif := hyperliquid.TifGtc
		switch intent.TimeInForce {
		case tradingdomain.TimeInForceIOC:
			tif = hyperliquid.TifIoc
		}
		if intent.PostOnly {
			tif = hyperliquid.TifAlo
		}
		orderType = hyperliquid.OrderType{Limit: &hyperliquid.LimitOrderType{Tif: tif}}
	}
	priceValue, err := tradingdomain.NewPrice(decimal.NewFromFloat(price))
	if err != nil {
		return base, err
	}
	base.LimitPrice = priceValue
	reduceOnly := intent.ReduceOnly
	var ack hyperliquid.OrderStatus
	if isXyz {
		ack, err = t.placeXyzOrder(ctx, coin, isBuy, formatted.Value.InexactFloat64(), price, reduceOnly)
	} else {
		order := hyperliquid.CreateOrderRequest{
			Coin: coin, IsBuy: isBuy, Size: formatted.Value.InexactFloat64(), Price: price,
			OrderType: orderType, ReduceOnly: reduceOnly,
		}
		ack, err = t.exchange.Order(ctx, order, nil)
	}
	if err != nil {
		return base, fmt.Errorf("failed to submit Hyperliquid order: %w", err)
	}
	base.RequestedQuantity = submittedQuantity
	if intent.Type == tradingdomain.OrderTypeMarket && intent.Effect == tradingdomain.EffectOpen {
		return openFillResult(base, ack)
	}
	return orderAcknowledgementReport(base, ack, submittedQuantity)
}

// CancelOrders 按作用域撤销订单。Hyperliquid 无法区分止损与止盈，因此保护单作用域会撤销该币种的全部挂单。
func (t *HyperliquidTrader) CancelOrders(ctx context.Context, request tradingdomain.CancelOrderRequest) error {
	coin := convertSymbolToHyperliquid(request.Instrument.Symbol)
	switch request.Scope {
	case tradingdomain.CancelSingle:
		oid, err := strconv.ParseInt(strings.TrimSpace(request.OrderID), 10, 64)
		if err != nil || oid <= 0 {
			return fmt.Errorf("invalid order ID: %w", err)
		}
		if strings.HasPrefix(coin, "xyz:") {
			return t.cancelXyzOrder(ctx, oid)
		}
		if _, err := t.exchange.Cancel(ctx, coin, oid); err != nil {
			return fmt.Errorf("failed to cancel order: %w", err)
		}
		return nil
	case tradingdomain.CancelStopLoss, tradingdomain.CancelTakeProfit:
		logger.Infof("  ⚠️ Hyperliquid 无法区分止损/止盈订单，将撤销所有挂单")
		fallthrough
	case tradingdomain.CancelAllProtection, tradingdomain.CancelAll:
		if strings.HasPrefix(coin, "xyz:") {
			return t.cancelXyzOrders(ctx, coin)
		}
		openOrders, err := t.exchange.Info().OpenOrders(ctx, t.walletAddr)
		if err != nil {
			return fmt.Errorf("failed to get pending orders: %w", err)
		}
		for _, order := range openOrders {
			if order.Coin != coin {
				continue
			}
			if _, err := t.exchange.Cancel(ctx, coin, order.Oid); err != nil {
				logger.Infof("  ⚠ 撤销订单（oid=%d）失败：%v", order.Oid, err)
			}
		}
		return nil
	default:
		return fmt.Errorf("invalid cancel scope %q", request.Scope)
	}
}

// cancelXyzOrders 撤销 xyz dex 资产（股票、外汇、商品）的所有挂单
func (t *HyperliquidTrader) cancelXyzOrders(ctx context.Context, coin string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	// 查询 xyz dex 挂单
	reqBody := hyperliquidInfoRequest{Type: "openOrders", User: t.walletAddr, Dex: "xyz"}

	jsonBody, err := json.Marshal(reqBody)
	if err != nil {
		return fmt.Errorf("failed to marshal request: %w", err)
	}

	apiURL := "https://api.hyperliquid.xyz/info"

	req, err := http.NewRequestWithContext(ctx, "POST", apiURL, bytes.NewBuffer(jsonBody))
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
			if err := t.cancelXyzOrder(ctx, order.Oid); err != nil {
				logger.Infof("  ⚠ 撤销 xyz dex 订单（oid=%d）失败：%v", order.Oid, err)
				continue
			}
			canceledCount++
		}
	}

	if canceledCount == 0 {
		logger.Infof("  ℹ %s 没有需要撤销的 xyz dex 挂单", coin)
	} else {
		logger.Infof("  ✓ 已撤销 %d 个 xyz dex 订单（标的：%s）", canceledCount, coin)
	}

	return nil
}

// cancelXyzOrder 按 oid 撤销单个 xyz dex 订单
func (t *HyperliquidTrader) cancelXyzOrder(ctx context.Context, oid int64) error {
	if ctx == nil {
		ctx = context.Background()
	}
	// 获取此订单的资产索引（cancel 操作需要）
	// 对于撤单，我们使用 oid 构造 cancel action

	action := hyperliquid.CancelAction{
		Type:    "cancel",
		Cancels: []hyperliquid.CancelOrderWire{{Asset: int(oid), OrderID: oid}},
	}

	// 对操作签名
	nonce := time.Now().UnixMilli()
	isMainnet := !t.isTestnet
	vaultAddress := ""

	sig, err := hyperliquid.SignL1Action(t.privateKey, action, vaultAddress, nonce, nil, isMainnet)
	if err != nil {
		return fmt.Errorf("failed to sign cancel action: %w", err)
	}

	payload := hyperliquidExchangePayload{Action: action, Nonce: nonce, Signature: sig}

	apiURL := hyperliquid.MainnetAPIURL
	if t.isTestnet {
		apiURL = hyperliquid.TestnetAPIURL
	}

	jsonData, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL+"/exchange", bytes.NewBuffer(jsonData))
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
func (t *HyperliquidTrader) placeXyzOrder(ctx context.Context, coin string, isBuy bool, size float64, price float64, reduceOnly bool) (hyperliquid.OrderStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	// 如果未缓存则获取 xyz meta
	t.xyzMetaMutex.RLock()
	hasMeta := t.xyzMeta != nil
	t.xyzMetaMutex.RUnlock()

	if !hasMeta {
		if err := t.fetchXyzMeta(ctx); err != nil {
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

	logger.Infof("📝 正在直接提交 xyz dex 订单：%s %s size=%.4f price=%.4f metaIndex=%d assetIndex=%d（公式：100000 + 1*10000 + %d）reduceOnly=%v",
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
	payload := hyperliquidExchangePayload{Action: action, Nonce: nonce, Signature: sig}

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

	logger.Infof("📤 正在向 %s/exchange 发送 xyz dex 订单", apiURL)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL+"/exchange", bytes.NewBuffer(jsonData))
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

// placeXyzTriggerOrder 在 xyz dex 下提交触发单（止损或止盈），返回交易所订单号。
func (t *HyperliquidTrader) placeXyzTriggerOrder(ctx context.Context, coin string, isBuy bool, size float64, triggerPrice float64, tpsl string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	t.xyzMetaMutex.RLock()
	hasMeta := t.xyzMeta != nil
	t.xyzMetaMutex.RUnlock()
	if !hasMeta {
		if err := t.fetchXyzMeta(ctx); err != nil {
			return "", fmt.Errorf("failed to fetch xyz meta: %w", err)
		}
	}
	metaIndex := t.getXyzAssetIndex(coin)
	if metaIndex < 0 {
		return "", fmt.Errorf("xyz asset %s not found in meta", coin)
	}
	const xyzPerpDexIndex = 1
	assetIndex := 100000 + xyzPerpDexIndex*10000 + metaIndex
	szDecimals := t.getXyzSzDecimals(coin)
	multiplier := 1.0
	for range szDecimals {
		multiplier *= 10.0
	}
	roundedSize := float64(int(size*multiplier+0.5)) / multiplier
	roundedPrice := t.roundPriceToSigfigs(triggerPrice)
	orderWire := hyperliquid.OrderWire{
		Asset: assetIndex, IsBuy: isBuy, LimitPx: floatToWireStr(roundedPrice),
		Size: floatToWireStr(roundedSize), ReduceOnly: true,
		OrderType: hyperliquid.OrderWireType{Trigger: &hyperliquid.OrderWireTypeTrigger{
			TriggerPx: floatToWireStr(roundedPrice), IsMarket: true, Tpsl: hyperliquid.Tpsl(tpsl),
		}},
	}
	action := hyperliquid.OrderAction{Type: "order", Orders: []hyperliquid.OrderWire{orderWire}, Grouping: hyperliquid.NewOrderGroupingNA()}
	nonce := time.Now().UnixMilli()
	sig, err := hyperliquid.SignL1Action(t.privateKey, action, "", nonce, nil, !t.isTestnet)
	if err != nil {
		return "", fmt.Errorf("failed to sign xyz dex trigger order: %w", err)
	}
	payload := hyperliquidExchangePayload{Action: action, Nonce: nonce, Signature: sig}
	apiURL := hyperliquid.MainnetAPIURL
	if t.isTestnet {
		apiURL = hyperliquid.TestnetAPIURL
	}
	jsonData, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("failed to marshal payload: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL+"/exchange", bytes.NewBuffer(jsonData))
	if err != nil {
		return "", fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return "", fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("failed to read response body: %w", err)
	}
	var result struct {
		Status   string `json:"status"`
		Response struct {
			Data struct {
				Statuses []struct {
					Resting *struct {
						Oid int64 `json:"oid"`
					} `json:"resting,omitempty"`
					Filled *struct {
						Oid int64 `json:"oid"`
					} `json:"filled,omitempty"`
					Error *string `json:"error,omitempty"`
				} `json:"statuses"`
			} `json:"data"`
		} `json:"response"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return "", fmt.Errorf("xyz dex %s order failed, status=%d, body=%s", tpsl, resp.StatusCode, string(body))
	}
	if result.Status != "ok" {
		return "", fmt.Errorf("xyz dex %s order failed: status=%s, body=%s", tpsl, result.Status, string(body))
	}
	if len(result.Response.Data.Statuses) > 0 {
		status := result.Response.Data.Statuses[0]
		if status.Error != nil {
			return "", fmt.Errorf("xyz dex %s order error: %s", tpsl, *status.Error)
		}
		if status.Resting != nil && status.Resting.Oid > 0 {
			return strconv.FormatInt(status.Resting.Oid, 10), nil
		}
		if status.Filled != nil && status.Filled.Oid > 0 {
			return strconv.FormatInt(status.Filled.Oid, 10), nil
		}
	}
	return "", nil
}

// SubmitProtection 提交止损或止盈触发单。
func (t *HyperliquidTrader) SubmitProtection(ctx context.Context, intent tradingdomain.ProtectionIntent) (tradingdomain.OrderReport, error) {
	base := tradingdomain.OrderReport{
		ClientOrderID: intent.ClientOrderID, Instrument: intent.Instrument, Effect: tradingdomain.EffectProtect,
		PositionSide: intent.PositionSide, State: tradingdomain.OrderUnknown,
		RequestedQuantity: intent.Quantity, Commission: tradingdomain.ZeroMoney("USDC"), ObservedAt: time.Now().UTC(),
	}
	if intent.PositionSide != tradingdomain.PositionLong && intent.PositionSide != tradingdomain.PositionShort {
		return base, fmt.Errorf("invalid protection position side %q", intent.PositionSide)
	}
	if intent.Kind != tradingdomain.ProtectionStopLoss && intent.Kind != tradingdomain.ProtectionTakeProfit {
		return base, fmt.Errorf("invalid protection kind %q", intent.Kind)
	}
	coin := convertSymbolToHyperliquid(intent.Instrument.Symbol)
	isXyz := strings.HasPrefix(coin, "xyz:")
	isBuy := intent.PositionSide == tradingdomain.PositionShort
	roundedTrigger := t.roundPriceToSigfigs(intent.TriggerPrice.Decimal().InexactFloat64())
	formatted, err := t.FormatQuantity(ctx, intent.Instrument, intent.Quantity)
	if err != nil {
		return base, err
	}
	if !formatted.Value.IsPositive() {
		return base, fmt.Errorf("protection quantity %s is not positive", intent.Quantity)
	}
	tpsl := "sl"
	if intent.Kind == tradingdomain.ProtectionTakeProfit {
		tpsl = "tp"
	}
	orderSide := tradingdomain.OrderSell
	if isBuy {
		orderSide = tradingdomain.OrderBuy
	}
	base.Side = orderSide
	if isXyz {
		oid, err := t.placeXyzTriggerOrder(ctx, coin, isBuy, formatted.Value.InexactFloat64(), roundedTrigger, tpsl)
		if err != nil {
			return base, fmt.Errorf("failed to submit xyz protection: %w", err)
		}
		base.VenueOrderID = oid
		base.State = tradingdomain.OrderOpen
		base.ObservedAt = time.Now().UTC()
		return base, nil
	}
	order := hyperliquid.CreateOrderRequest{
		Coin: coin, IsBuy: isBuy, Size: formatted.Value.InexactFloat64(), Price: roundedTrigger,
		OrderType:  hyperliquid.OrderType{Trigger: &hyperliquid.TriggerOrderType{TriggerPx: roundedTrigger, IsMarket: true, Tpsl: hyperliquid.Tpsl(tpsl)}},
		ReduceOnly: true,
	}
	ack, err := t.exchange.Order(ctx, order, nil)
	if err != nil {
		return base, fmt.Errorf("failed to submit Hyperliquid protection: %w", err)
	}
	submitted, _ := tradingdomain.NewQuantity(formatted.Value)
	return orderAcknowledgementReport(base, ack, submitted)
}

// Order 查询订单状态。
func (t *HyperliquidTrader) Order(ctx context.Context, instrument tradingdomain.InstrumentID, orderID string) (tradingdomain.OrderReport, error) {
	oid, err := strconv.ParseInt(strings.TrimSpace(orderID), 10, 64)
	if err != nil || oid <= 0 {
		return tradingdomain.OrderReport{}, fmt.Errorf("invalid order ID %q", orderID)
	}
	response, err := t.exchange.Info().QueryOrderByOid(ctx, t.walletAddr, oid)
	if err != nil {
		return tradingdomain.OrderReport{}, fmt.Errorf("query order %d: %w", oid, err)
	}
	return hyperliquidOrderStatusReport(instrument, oid, response)
}

func hyperliquidOrderStatusReport(instrument tradingdomain.InstrumentID, oid int64, response *hyperliquid.OrderQueryResult) (tradingdomain.OrderReport, error) {
	expectedCoin := convertSymbolToHyperliquid(instrument.Symbol)
	if response == nil || response.Status != hyperliquid.OrderQueryStatusSuccess || response.Order.Order.Oid != oid || response.Order.Order.Coin != expectedCoin {
		return tradingdomain.OrderReport{}, fmt.Errorf("order %d not confirmed for %s", oid, expectedCoin)
	}
	order := response.Order.Order
	original, err := decimal.NewFromString(strings.TrimSpace(order.OrigSz))
	if err != nil || !original.IsPositive() {
		return tradingdomain.OrderReport{}, fmt.Errorf("invalid original size for order %d", oid)
	}
	remaining, err := decimal.NewFromString(strings.TrimSpace(order.Sz))
	if err != nil || remaining.IsNegative() || remaining.GreaterThan(original) {
		return tradingdomain.OrderReport{}, fmt.Errorf("invalid remaining size for order %d", oid)
	}
	executed := original.Sub(remaining)
	state := tradingdomain.OrderUnknown
	upper := strings.ToUpper(string(response.Order.Status))
	switch {
	case upper == "FILLED":
		state = tradingdomain.OrderFilled
		executed = original
	case upper == "OPEN":
		if executed.IsPositive() {
			state = tradingdomain.OrderPartiallyFilled
		} else {
			state = tradingdomain.OrderOpen
		}
	case strings.HasSuffix(upper, "CANCELED") || upper == "SCHEDULEDCANCEL":
		state = tradingdomain.OrderCanceled
	case strings.HasSuffix(upper, "REJECTED"):
		state = tradingdomain.OrderRejected
		executed = decimal.Zero
	default:
		return tradingdomain.OrderReport{}, fmt.Errorf("unconfirmed status %q for order %d", upper, oid)
	}
	report := tradingdomain.OrderReport{
		VenueOrderID: strconv.FormatInt(oid, 10), Instrument: instrument, State: state,
		Commission: tradingdomain.ZeroMoney("USDC"), ObservedAt: time.Now().UTC(),
	}
	report.RequestedQuantity, _ = tradingdomain.NewQuantity(original)
	report.FilledQuantity, _ = tradingdomain.NewQuantity(executed)
	return report, nil
}

// OrderByClientIndex 在 Hyperliquid 上不支持按客户端序号查询。
func (t *HyperliquidTrader) OrderByClientIndex(context.Context, tradingdomain.InstrumentID, int64) (tradingdomain.OrderReport, error) {
	return tradingdomain.OrderReport{}, fmt.Errorf("client order index lookup is not supported by Hyperliquid")
}

func hyperliquidSideFromOpenOrder(side string) tradingdomain.OrderSide {
	switch strings.ToLower(strings.TrimSpace(side)) {
	case "a", "ask", "sell", "s":
		return tradingdomain.OrderSell
	default:
		return tradingdomain.OrderBuy
	}
}

func hyperliquidRestingPositionSide(side tradingdomain.OrderSide) tradingdomain.PositionSide {
	if side == tradingdomain.OrderSell {
		return tradingdomain.PositionShort
	}
	return tradingdomain.PositionLong
}

// OpenOrders 获取指定交易对象的全部挂单。
func (t *HyperliquidTrader) OpenOrders(ctx context.Context, instrument tradingdomain.InstrumentID) ([]tradingdomain.RestingOrder, error) {
	coin := convertSymbolToHyperliquid(instrument.Symbol)
	if strings.HasPrefix(coin, "xyz:") {
		return t.openXyzOrders(ctx, instrument, coin)
	}
	openOrders, err := t.exchange.Info().OpenOrders(ctx, t.walletAddr)
	if err != nil {
		return nil, fmt.Errorf("failed to get open orders: %w", err)
	}
	result := make([]tradingdomain.RestingOrder, 0)
	for _, order := range openOrders {
		if order.Coin != coin {
			continue
		}
		price, _ := tradingdomain.NewPrice(decimal.NewFromFloat(order.LimitPx))
		quantity, _ := tradingdomain.NewQuantity(decimal.NewFromFloat(order.Size).Abs())
		side := hyperliquidSideFromOpenOrder(order.Side)
		resting := tradingdomain.RestingOrder{
			OrderID: strconv.FormatInt(order.Oid, 10), Instrument: instrument, Side: side,
			PositionSide: hyperliquidRestingPositionSide(side), Type: tradingdomain.OrderTypeLimit,
			Price: price, Quantity: quantity, State: tradingdomain.OrderOpen,
		}
		if order.Cloid != nil {
			if key, err := tradingdomain.NewIdempotencyKey(*order.Cloid); err == nil {
				resting.ClientOrderID = key
			}
		}
		result = append(result, resting)
	}
	return result, nil
}

func (t *HyperliquidTrader) openXyzOrders(ctx context.Context, instrument tradingdomain.InstrumentID, coin string) ([]tradingdomain.RestingOrder, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	reqBody := hyperliquidInfoRequest{Type: "openOrders", User: t.walletAddr, Dex: "xyz"}
	jsonBody, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, "POST", "https://api.hyperliquid.xyz/info", bytes.NewBuffer(jsonBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to execute request: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("xyz dex openOrders API error (status %d): %s", resp.StatusCode, string(body))
	}
	var rows []struct {
		Coin    string `json:"coin"`
		Oid     int64  `json:"oid"`
		Side    string `json:"side"`
		LimitPx string `json:"limitPx"`
		Sz      string `json:"sz"`
	}
	if err := json.Unmarshal(body, &rows); err != nil {
		return nil, fmt.Errorf("failed to parse open orders: %w", err)
	}
	result := make([]tradingdomain.RestingOrder, 0)
	for _, row := range rows {
		if row.Coin != coin {
			continue
		}
		priceRaw, err := decimal.NewFromString(strings.TrimSpace(row.LimitPx))
		if err != nil {
			return nil, err
		}
		qtyRaw, err := decimal.NewFromString(strings.TrimSpace(row.Sz))
		if err != nil {
			return nil, err
		}
		price, _ := tradingdomain.NewPrice(priceRaw)
		quantity, _ := tradingdomain.NewQuantity(qtyRaw.Abs())
		side := hyperliquidSideFromOpenOrder(row.Side)
		result = append(result, tradingdomain.RestingOrder{
			OrderID: strconv.FormatInt(row.Oid, 10), Instrument: instrument, Side: side,
			PositionSide: hyperliquidRestingPositionSide(side), Type: tradingdomain.OrderTypeLimit,
			Price: price, Quantity: quantity, State: tradingdomain.OrderOpen,
		})
	}
	return result, nil
}

// OrderBook 获取指定交易对象的订单簿。
func (t *HyperliquidTrader) OrderBook(ctx context.Context, instrument tradingdomain.InstrumentID, depth int) (tradingdomain.OrderBook, error) {
	coin := convertSymbolToHyperliquid(instrument.Symbol)
	l2Book, err := t.exchange.Info().L2Snapshot(ctx, coin)
	if err != nil {
		return tradingdomain.OrderBook{}, fmt.Errorf("failed to get order book: %w", err)
	}
	if l2Book == nil || len(l2Book.Levels) < 2 {
		return tradingdomain.OrderBook{}, fmt.Errorf("invalid order book data")
	}
	convert := func(levels []hyperliquid.Level) ([]tradingdomain.PriceLevel, error) {
		result := make([]tradingdomain.PriceLevel, 0, len(levels))
		for i, level := range levels {
			if depth > 0 && i >= depth {
				break
			}
			price, err := tradingdomain.NewPrice(decimal.NewFromFloat(level.Px))
			if err != nil {
				return nil, err
			}
			quantity, err := tradingdomain.NewQuantity(decimal.NewFromFloat(level.Sz))
			if err != nil {
				return nil, err
			}
			result = append(result, tradingdomain.PriceLevel{Price: price, Quantity: quantity})
		}
		return result, nil
	}
	book := tradingdomain.OrderBook{Instrument: instrument}
	if book.Bids, err = convert(l2Book.Levels[0]); err != nil {
		return book, err
	}
	if book.Asks, err = convert(l2Book.Levels[1]); err != nil {
		return book, err
	}
	return book, nil
}
