package lighter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	tradingdomain "nofx/domain/trading"
	"nofx/logger"
	"strconv"
	"strings"
	"time"

	"github.com/elliottech/lighter-go/types"
	"github.com/shopspring/decimal"
)

// SubmitOrder 提交市价或限价订单。
func (t *LighterTraderV2) SubmitOrder(ctx context.Context, intent tradingdomain.OrderIntent) (tradingdomain.OrderReport, error) {
	base := tradingdomain.OrderReport{
		ClientOrderID: intent.ClientOrderID, Instrument: intent.Instrument, Effect: intent.Effect,
		PositionSide: intent.PositionSide, Side: intent.Side, State: tradingdomain.OrderUnknown,
		RequestedQuantity: intent.Quantity, LimitPrice: intent.Price,
		Commission: tradingdomain.ZeroMoney("USDC"), ObservedAt: time.Now().UTC(),
	}
	if intent.Type != tradingdomain.OrderTypeMarket && intent.Type != tradingdomain.OrderTypeLimit {
		return base, fmt.Errorf("Lighter typed venue supports market and limit orders only, got %s", intent.Type)
	}
	if !intent.Side.Valid() {
		return base, fmt.Errorf("invalid order side %q", intent.Side)
	}
	if intent.Effect == tradingdomain.EffectProtect {
		return base, fmt.Errorf("protective orders must use SubmitProtection")
	}
	if intent.Type == tradingdomain.OrderTypeMarket && intent.Effect == tradingdomain.EffectOpen {
		if err := t.CancelOrders(ctx, tradingdomain.CancelOrderRequest{Scope: tradingdomain.CancelAll, Instrument: intent.Instrument}); err != nil {
			return base, fmt.Errorf("cancel old pending orders before opening %s: %w", intent.Instrument.Symbol, err)
		}
	}
	if intent.Leverage > 0 {
		if err := t.SetLeverage(ctx, intent.Instrument, intent.Leverage); err != nil {
			logger.Warnf("设置杠杆失败：%v", err)
		}
	}
	var report tradingdomain.OrderReport
	var err error
	if intent.Type == tradingdomain.OrderTypeMarket && intent.Effect == tradingdomain.EffectClose {
		report, err = t.closePositionIntent(ctx, intent, base)
	} else {
		report, err = t.createOrderIntent(ctx, intent, base)
	}
	if err != nil {
		return report, err
	}
	if intent.Type == tradingdomain.OrderTypeMarket && intent.Effect == tradingdomain.EffectOpen && !report.HasFill() {
		return report, fmt.Errorf("open %s order %s ended %s without a fill", intent.PositionSide, report.VenueOrderID, report.State)
	}
	return report, nil
}

// 仅截断超出市场精度的数字，绝不受二进制舍入伪影影响。
func scaledQuantity(quantity float64, precision int) (int64, error) {
	if quantity <= 0 || math.IsNaN(quantity) || math.IsInf(quantity, 0) || precision < 0 || precision > 18 {
		return 0, fmt.Errorf("invalid quantity %v or precision %d", quantity, precision)
	}
	units := decimal.NewFromFloat(quantity).Shift(int32(precision)).BigInt()
	if !units.IsInt64() || units.Sign() <= 0 {
		return 0, fmt.Errorf("quantity %v outside market precision range", quantity)
	}
	return units.Int64(), nil
}

// createOrderIntent 使用官方 SDK 签名并提交订单，返回规范订单回执。
func (t *LighterTraderV2) createOrderIntent(ctx context.Context, intent tradingdomain.OrderIntent, base tradingdomain.OrderReport) (tradingdomain.OrderReport, error) {
	if t.txClient == nil {
		return base, fmt.Errorf("TxClient not initialized")
	}
	marketInfo, err := t.getMarketInfo(intent.Instrument.Symbol)
	if err != nil {
		return base, fmt.Errorf("failed to get market info: %w", err)
	}
	if !intent.Quantity.Decimal().IsPositive() {
		return base, fmt.Errorf("invalid quantity %s", intent.Quantity)
	}
	clientOrderIndex := nextClientOrderIndex()
	orderTypeValue := uint8(0)
	if intent.Type == tradingdomain.OrderTypeMarket {
		orderTypeValue = 1
	}
	baseAmount, err := scaledQuantity(intent.Quantity.Decimal().InexactFloat64(), marketInfo.SizeDecimals)
	if err != nil {
		return base, err
	}
	priceScale := decimal.NewFromInt(pow10(marketInfo.PriceDecimals))
	priceValue := int64(0)
	if intent.Type == tradingdomain.OrderTypeLimit {
		if !intent.Price.IsPositive() {
			return base, fmt.Errorf("limit order requires positive price")
		}
		priceValue = intent.Price.Decimal().Mul(priceScale).Truncate(0).IntPart()
	} else {
		marketPrice, err := t.MarketPrice(ctx, intent.Instrument)
		if err != nil {
			return base, fmt.Errorf("failed to get market price: %w", err)
		}
		factor := decimal.RequireFromString("1.05")
		if intent.Side == tradingdomain.OrderSell {
			factor = decimal.RequireFromString("0.95")
		}
		priceValue = marketPrice.Decimal().Mul(factor).Mul(priceScale).Truncate(0).IntPart()
	}
	if priceValue < 0 || priceValue > math.MaxUint32 {
		return base, fmt.Errorf("order price out of range")
	}
	orderExpiry := int64(0)
	timeInForce := uint8(0)
	if intent.Type == tradingdomain.OrderTypeLimit {
		timeInForce = 1
		orderExpiry = time.Now().Add(7 * 24 * time.Hour).UnixMilli()
	}
	reduceOnlyValue := uint8(0)
	if intent.ReduceOnly {
		reduceOnlyValue = 1
	}
	txReq := &types.CreateOrderTxReq{
		MarketIndex: int64(marketInfo.MarketID), ClientOrderIndex: clientOrderIndex,
		BaseAmount: baseAmount, Price: uint32(priceValue), IsAsk: boolToUint8(intent.Side == tradingdomain.OrderSell),
		Type: orderTypeValue, TimeInForce: timeInForce, ReduceOnly: reduceOnlyValue,
		TriggerPrice: 0, OrderExpiry: orderExpiry,
	}
	nonce := int64(-1)
	apiKeyIdx := t.apiKeyIndex
	tx, err := t.txClient.GetCreateOrderTransaction(txReq, &types.TransactOpts{
		FromAccountIndex: &t.accountIndex, ApiKeyIndex: &apiKeyIdx, Nonce: &nonce,
	})
	if err != nil {
		return base, fmt.Errorf("failed to sign order: %w", err)
	}
	txInfo, err := tx.GetTxInfo()
	if err != nil {
		return base, fmt.Errorf("failed to get tx info: %w", err)
	}
	submittedQuantity, err := tradingdomain.NewQuantity(decimal.New(baseAmount, -int32(marketInfo.SizeDecimals)))
	if err != nil {
		return base, err
	}
	base.ClientOrderIndex = clientOrderIndex
	base.RequestedQuantity = submittedQuantity
	submitted, err := t.submitTx(ctx, int(tx.GetTxType()), txInfo)
	if err != nil {
		if errors.Is(err, errSubmissionUnknown) {
			base.State = tradingdomain.OrderPendingConfirmation
			base.ObservedAt = time.Now().UTC()
			return base, fmt.Errorf("client_order_index %d: %w", clientOrderIndex, err)
		}
		return base, fmt.Errorf("failed to submit order: %w", err)
	}
	order, err := t.awaitOrder(ctx, marketInfo.MarketID, clientOrderIndex, intent.Type == tradingdomain.OrderTypeMarket)
	if err != nil {
		base.State = tradingdomain.OrderPendingConfirmation
		base.ObservedAt = time.Now().UTC()
		return base, fmt.Errorf("submitted %s tx %v, client_order_index %d: %w; reconcile before retrying", intent.Instrument.Symbol, submitted.TxHash, clientOrderIndex, err)
	}
	report, err := lighterOrderResponseReport(order, base)
	if err != nil {
		return base, fmt.Errorf("order %d: %w", order.OrderIndex, err)
	}
	if report.FilledQuantity.Decimal().GreaterThan(submittedQuantity.Decimal()) {
		return base, fmt.Errorf("order %d exceeds submitted size", order.OrderIndex)
	}
	if intent.Type == tradingdomain.OrderTypeMarket && report.HasFill() {
		if report.FilledQuantity.Decimal().LessThan(submittedQuantity.Decimal()) {
			report.State = tradingdomain.OrderPartiallyFilled
		} else {
			report.State = tradingdomain.OrderFilled
		}
	}
	return report, nil
}

func lighterOrderResponseReport(order OrderResponse, base tradingdomain.OrderReport) (tradingdomain.OrderReport, error) {
	report := base
	if order.ClientOrderIndex > 0 {
		report.ClientOrderIndex = order.ClientOrderIndex
	}
	if order.OrderIndex > 0 {
		report.VenueOrderID = strconv.FormatInt(order.OrderIndex, 10)
	} else if order.OrderID != "" {
		report.VenueOrderID = order.OrderID
	}
	if initial, err := decimal.NewFromString(strings.TrimSpace(order.InitialBaseAmount)); err == nil && initial.IsPositive() {
		report.RequestedQuantity, _ = tradingdomain.NewQuantity(initial)
	}
	filled := decimal.Zero
	if strings.TrimSpace(order.FilledBaseAmount) != "" {
		parsed, err := decimal.NewFromString(strings.TrimSpace(order.FilledBaseAmount))
		if err != nil || parsed.IsNegative() {
			return base, fmt.Errorf("invalid fill quantity %q", order.FilledBaseAmount)
		}
		filled = parsed
	}
	status := strings.ToUpper(strings.TrimSpace(order.Status))
	switch {
	case status == "FILLED":
		if !filled.IsPositive() {
			return base, fmt.Errorf("invalid fill quantity %q", order.FilledBaseAmount)
		}
		report.State = tradingdomain.OrderFilled
	case status == "PARTIALLY_FILLED":
		report.State = tradingdomain.OrderPartiallyFilled
	case status == "OPEN" || status == "NEW" || status == "":
		if filled.IsPositive() {
			report.State = tradingdomain.OrderPartiallyFilled
		} else {
			report.State = tradingdomain.OrderOpen
		}
	case status == "CANCELED" || strings.HasPrefix(status, "CANCELED-") || strings.HasPrefix(status, "CANCELLED"):
		report.State = tradingdomain.OrderCanceled
	default:
		report.State = tradingdomain.OrderUnknown
		report.Reason = order.Status
	}
	if filled.IsPositive() {
		report.FilledQuantity, _ = tradingdomain.NewQuantity(filled)
		if quote, err := decimal.NewFromString(strings.TrimSpace(order.FilledQuoteAmount)); err == nil && quote.IsPositive() {
			report.AverageFillPrice, _ = tradingdomain.NewPrice(quote.Div(filled))
		}
	}
	report.ObservedAt = time.Now().UTC()
	return report, nil
}

// SendTxResponse 发送交易响应。
type SendTxResponse struct {
	Code                   int    `json:"code"`
	Message                string `json:"message"`
	TxHash                 string `json:"tx_hash"`
	PredictedExecutionTime int64  `json:"predicted_execution_time_ms"`
	Data                   struct {
		TxHash string `json:"tx_hash"`
	} `json:"data"`
}

type submitTxResult struct {
	TxHash  string
	Status  string
	OrderID string
}

type pendingProtectionError struct {
	index int64
	err   error
}

func (e *pendingProtectionError) Error() string {
	return fmt.Sprintf("protection order %d: %v", e.index, e.err)
}
func (e *pendingProtectionError) Unwrap() error             { return e.err }
func (e *pendingProtectionError) PendingClientIndex() int64 { return e.index }

var errSubmissionUnknown = errors.New("sendTx outcome unknown; reconcile before retrying")

// submitTx 使用 multipart/form-data 向 LIGHTER API 提交已签名交易。
func (t *LighterTraderV2) submitTx(ctx context.Context, txType int, txInfo string) (submitTxResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("tx_type", strconv.Itoa(txType)); err != nil {
		return submitTxResult{}, fmt.Errorf("failed to write tx_type: %w", err)
	}
	if err := writer.WriteField("tx_info", txInfo); err != nil {
		return submitTxResult{}, fmt.Errorf("failed to write tx_info: %w", err)
	}
	if err := writer.WriteField("price_protection", "false"); err != nil {
		return submitTxResult{}, fmt.Errorf("failed to write price_protection: %w", err)
	}
	if err := writer.Close(); err != nil {
		return submitTxResult{}, fmt.Errorf("failed to close multipart writer: %w", err)
	}
	endpoint := fmt.Sprintf("%s/api/v1/sendTx", t.baseURL)
	httpReq, err := http.NewRequestWithContext(ctx, "POST", endpoint, &body)
	if err != nil {
		return submitTxResult{}, err
	}
	httpReq.Header.Set("Content-Type", writer.FormDataContentType())
	resp, err := t.client.Do(httpReq)
	if err != nil {
		return submitTxResult{}, fmt.Errorf("%w: %w", errSubmissionUnknown, err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return submitTxResult{}, fmt.Errorf("%w: %w", errSubmissionUnknown, err)
	}
	var sendResp SendTxResponse
	if resp.StatusCode >= 500 || resp.StatusCode == http.StatusRequestTimeout || json.Unmarshal(respBody, &sendResp) != nil || sendResp.Code == 0 || (resp.StatusCode != http.StatusOK && sendResp.Code == 200) {
		return submitTxResult{}, fmt.Errorf("%w (HTTP %d)", errSubmissionUnknown, resp.StatusCode)
	}
	logger.Debugf("API 响应：%s", string(respBody))
	if sendResp.Code != 200 {
		if (sendResp.Code == 21120 || sendResp.Code == 29500) && strings.Contains(sendResp.Message, "invalid signature") {
			if !t.apiKeyValid {
				return submitTxResult{}, fmt.Errorf("API Key MISMATCH (code %d): The API key stored in NOFX does not match the one registered on Lighter. Please update your Lighter API key in Exchange settings at app.lighter.xyz", sendResp.Code)
			}
			return submitTxResult{}, fmt.Errorf("API Key signature invalid (code %d): Please verify your Lighter API Key in Exchange settings matches the key registered at app.lighter.xyz", sendResp.Code)
		}
		return submitTxResult{}, fmt.Errorf("failed to submit order (code %d): %s", sendResp.Code, sendResp.Message)
	}
	txHash := sendResp.TxHash
	if txHash == "" {
		txHash = sendResp.Data.TxHash
	}
	logger.Infof("✓ 订单已提交到 LIGHTER - tx_hash：%s", txHash)
	return submitTxResult{TxHash: txHash, Status: "submitted", OrderID: txHash}, nil
}

// normalizeSymbol 将 NOFX symbol 格式转换为 Lighter 格式
// NOFX 使用 "BTC-PERP"、"BTCUSDT" 等，Lighter 使用 "BTC"、"ETH" 等。
func normalizeSymbol(symbol string) string {
	// 移除常见后缀
	s := strings.TrimSuffix(symbol, "-PERP")
	s = strings.TrimSuffix(s, "USDT")
	s = strings.TrimSuffix(s, "USDC")
	s = strings.TrimSuffix(s, "/USDT")
	s = strings.TrimSuffix(s, "/USDC")
	return strings.ToUpper(s)
}

// getMarketInfo 获取包括精度在内的市场信息 —— 从 API 动态获取
func (t *LighterTraderV2) getMarketInfo(symbol string) (*MarketInfo, error) {
	// 将 symbol 规范化为 Lighter 格式
	normalizedSymbol := normalizeSymbol(symbol)

	// 从 API 获取市场列表（缓存 1 小时）
	markets, err := t.fetchMarketList()
	if err != nil {
		return nil, fmt.Errorf("failed to fetch market list: %w", err)
	}

	// 2. 按 symbol 查找市场
	for _, market := range markets {
		if market.Symbol == normalizedSymbol {
			return &market, nil
		}
	}

	return nil, fmt.Errorf("unknown market symbol: %s (normalized: %s)", symbol, normalizedSymbol)
}

// getMarketIndex 获取市场索引（从 symbol 转换）—— 从 API 动态获取
func (t *LighterTraderV2) getMarketIndex(symbol string) (uint16, error) {
	marketInfo, err := t.getMarketInfo(symbol)
	if err != nil {
		// 回退到硬编码映射
		logger.Infof("⚠️  从 API 获取市场信息失败，使用硬编码映射：%v", err)
		normalizedSymbol := normalizeSymbol(symbol)
		return t.getFallbackMarketIndex(normalizedSymbol)
	}
	return marketInfo.MarketID, nil
}

// MarketInfo 市场信息
type MarketInfo struct {
	Symbol        string `json:"symbol"`
	MarketID      uint16 `json:"market_id"`
	SizeDecimals  int    `json:"size_decimals"`
	PriceDecimals int    `json:"price_decimals"`
}

// fetchMarketList 从 API 获取市场列表并缓存（TTL：1 小时）
func (t *LighterTraderV2) fetchMarketList() ([]MarketInfo, error) {
	// 检查缓存（TTL：1 小时）
	t.marketMutex.RLock()
	if len(t.marketListCache) > 0 && time.Since(t.marketListCacheTime) < time.Hour {
		cached := t.marketListCache
		t.marketMutex.RUnlock()
		return cached, nil
	}
	t.marketMutex.RUnlock()

	// 从 API 获取
	endpoint := fmt.Sprintf("%s/api/v1/orderBooks", t.baseURL)

	req, err := http.NewRequest("GET", endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := t.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	// 解析响应 —— Lighter API 返回 { code: 200, order_books: [...] }
	var apiResp struct {
		Code       int `json:"code"`
		OrderBooks []struct {
			Symbol                 string `json:"symbol"`
			MarketID               uint16 `json:"market_id"`
			Status                 string `json:"status"`
			SupportedSizeDecimals  int    `json:"supported_size_decimals"`
			SupportedPriceDecimals int    `json:"supported_price_decimals"`
		} `json:"order_books"`
	}

	if err := json.Unmarshal(body, &apiResp); err != nil {
		return nil, fmt.Errorf("failed to parse response: %w", err)
	}

	if apiResp.Code != 200 {
		return nil, fmt.Errorf("failed to get market list (code %d)", apiResp.Code)
	}

	// 转换为 MarketInfo 列表（仅活跃市场）
	markets := make([]MarketInfo, 0, len(apiResp.OrderBooks))
	for _, market := range apiResp.OrderBooks {
		if market.Status == "active" {
			markets = append(markets, MarketInfo{
				Symbol:        market.Symbol,
				MarketID:      market.MarketID,
				SizeDecimals:  market.SupportedSizeDecimals,
				PriceDecimals: market.SupportedPriceDecimals,
			})
		}
	}

	// 更新缓存
	t.marketMutex.Lock()
	t.marketListCache = markets
	t.marketListCacheTime = time.Now()
	t.marketMutex.Unlock()

	logger.Infof("✓ 已从 Lighter 获取 %d 个活跃市场", len(markets))
	return markets, nil
}

// getFallbackMarketIndex 硬编码回退映射（使用 Lighter symbol 格式）
func (t *LighterTraderV2) getFallbackMarketIndex(symbol string) (uint16, error) {
	// Lighter 使用 "BTC"、"ETH" 等简单 symbol 和 market_id
	fallbackMap := map[string]uint16{
		"ETH":  0,
		"BTC":  1,
		"SOL":  2,
		"DOGE": 3,
		"AVAX": 9,
		"XRP":  7,
		"LINK": 8,
		"SUI":  16,
		"BNB":  25,
	}

	if index, ok := fallbackMap[symbol]; ok {
		logger.Infof("✓ 使用硬编码市场索引：%s -> %d", symbol, index)
		return index, nil
	}

	return 0, fmt.Errorf("unknown market symbol: %s (try fetching market list)", symbol)
}

// SetLeverage 设置杠杆。
func (t *LighterTraderV2) SetLeverage(ctx context.Context, instrument tradingdomain.InstrumentID, leverage int) error {
	if t.txClient == nil {
		return fmt.Errorf("TxClient not initialized")
	}
	if leverage < 1 || leverage > 50 {
		return fmt.Errorf("leverage must be between 1 and 50, got %d", leverage)
	}
	marketInfo, err := t.getMarketInfo(instrument.Symbol)
	if err != nil {
		return fmt.Errorf("failed to get market info: %w", err)
	}
	initialMarginFraction := uint16((100.0 / float64(leverage)) * 100)
	txReq := &types.UpdateLeverageTxReq{
		MarketIndex: int64(marketInfo.MarketID), InitialMarginFraction: initialMarginFraction, MarginMode: 0,
	}
	nonce := int64(-1)
	tx, err := t.txClient.GetUpdateLeverageTransaction(txReq, &types.TransactOpts{Nonce: &nonce})
	if err != nil {
		return fmt.Errorf("failed to sign leverage transaction: %w", err)
	}
	txInfo, err := tx.GetTxInfo()
	if err != nil {
		return fmt.Errorf("failed to get tx info: %w", err)
	}
	result, err := t.submitTx(ctx, int(tx.GetTxType()), txInfo)
	if err != nil {
		return fmt.Errorf("failed to submit leverage transaction: %w", err)
	}
	logger.Infof("✓ 杠杆设置成功：%s = %dx（tx_hash：%v）", instrument.Symbol, leverage, result.TxHash)
	return nil
}

// SetMarginMode 设置保证金模式。
func (t *LighterTraderV2) SetMarginMode(ctx context.Context, instrument tradingdomain.InstrumentID, mode tradingdomain.MarginMode) error {
	if t.txClient == nil {
		return fmt.Errorf("TxClient not initialized")
	}
	marketInfo, err := t.getMarketInfo(instrument.Symbol)
	if err != nil {
		return fmt.Errorf("failed to get market info: %w", err)
	}
	marginMode := uint8(0)
	modeStr := "cross"
	switch mode {
	case tradingdomain.MarginCross:
	case tradingdomain.MarginIsolated:
		marginMode = 1
		modeStr = "isolated"
	default:
		return fmt.Errorf("invalid Lighter margin mode %q", mode)
	}
	initialMarginFraction := uint16(1000)
	if pos, err := t.getPositionContext(ctx, instrument.Symbol); err == nil && pos != nil && pos.Leverage > 0 {
		initialMarginFraction = uint16((100.0 / pos.Leverage) * 100)
	}
	txReq := &types.UpdateLeverageTxReq{
		MarketIndex: int64(marketInfo.MarketID), InitialMarginFraction: initialMarginFraction, MarginMode: marginMode,
	}
	nonce := int64(-1)
	tx, err := t.txClient.GetUpdateLeverageTransaction(txReq, &types.TransactOpts{Nonce: &nonce})
	if err != nil {
		return fmt.Errorf("failed to sign margin mode transaction: %w", err)
	}
	txInfo, err := tx.GetTxInfo()
	if err != nil {
		return fmt.Errorf("failed to get tx info: %w", err)
	}
	result, err := t.submitTx(ctx, int(tx.GetTxType()), txInfo)
	if err != nil {
		return fmt.Errorf("failed to submit margin mode transaction: %w", err)
	}
	logger.Infof("✓ 保证金模式设置成功：%s = %s（tx_hash：%v）", instrument.Symbol, modeStr, result.TxHash)
	return nil
}

// SubmitProtection 提交止损或止盈触发单。
func (t *LighterTraderV2) SubmitProtection(ctx context.Context, intent tradingdomain.ProtectionIntent) (tradingdomain.OrderReport, error) {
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
	orderSide := tradingdomain.OrderSell
	if intent.PositionSide == tradingdomain.PositionShort {
		orderSide = tradingdomain.OrderBuy
	}
	base.Side = orderSide
	if t.txClient == nil {
		return base, fmt.Errorf("TxClient not initialized")
	}
	return t.createProtectionOrderIntent(ctx, intent, base)
}

func (t *LighterTraderV2) createProtectionOrderIntent(ctx context.Context, intent tradingdomain.ProtectionIntent, base tradingdomain.OrderReport) (tradingdomain.OrderReport, error) {
	marketInfo, err := t.getMarketInfo(intent.Instrument.Symbol)
	if err != nil {
		return base, fmt.Errorf("failed to get market info: %w", err)
	}
	clientOrderIndex := nextClientOrderIndex()
	orderTypeValue := uint8(2)
	if intent.Kind == tradingdomain.ProtectionTakeProfit {
		orderTypeValue = 4
	}
	baseAmount, err := scaledQuantity(intent.Quantity.Decimal().InexactFloat64(), marketInfo.SizeDecimals)
	if err != nil {
		return base, err
	}
	priceScale := decimal.NewFromInt(pow10(marketInfo.PriceDecimals))
	triggerValue := intent.TriggerPrice.Decimal().Mul(priceScale).Truncate(0).IntPart()
	isAsk := intent.PositionSide == tradingdomain.PositionLong
	factor := decimal.RequireFromString("1.05")
	if isAsk {
		factor = decimal.RequireFromString("0.95")
	}
	priceValue := intent.TriggerPrice.Decimal().Mul(factor).Mul(priceScale).Truncate(0).IntPart()
	if triggerValue <= 0 || triggerValue > math.MaxUint32 || priceValue <= 0 || priceValue > math.MaxUint32 {
		return base, fmt.Errorf("protection price out of range")
	}
	txReq := &types.CreateOrderTxReq{
		MarketIndex: int64(marketInfo.MarketID), ClientOrderIndex: clientOrderIndex, BaseAmount: baseAmount,
		Price: uint32(priceValue), IsAsk: boolToUint8(isAsk), Type: orderTypeValue, TimeInForce: 0,
		ReduceOnly: 1, TriggerPrice: uint32(triggerValue), OrderExpiry: time.Now().Add(30 * 24 * time.Hour).UnixMilli(),
	}
	nonce := int64(-1)
	tx, err := t.txClient.GetCreateOrderTransaction(txReq, &types.TransactOpts{Nonce: &nonce})
	if err != nil {
		return base, fmt.Errorf("failed to sign stop order: %w", err)
	}
	txInfo, err := tx.GetTxInfo()
	if err != nil {
		return base, fmt.Errorf("failed to get tx info: %w", err)
	}
	submittedQuantity, err := tradingdomain.NewQuantity(decimal.New(baseAmount, -int32(marketInfo.SizeDecimals)))
	if err != nil {
		return base, err
	}
	base.ClientOrderIndex = clientOrderIndex
	base.RequestedQuantity = submittedQuantity
	result, err := t.submitTx(ctx, int(tx.GetTxType()), txInfo)
	if err != nil {
		if errors.Is(err, errSubmissionUnknown) {
			base.State = tradingdomain.OrderPendingConfirmation
			base.ObservedAt = time.Now().UTC()
			return base, &pendingProtectionError{index: clientOrderIndex, err: err}
		}
		return base, fmt.Errorf("failed to submit stop order: %w", err)
	}
	base.VenueOrderID = result.TxHash
	base.State = tradingdomain.OrderSubmitted
	base.ObservedAt = time.Now().UTC()
	return base, nil
}

// boolToUint8 将布尔值转换为 uint8
func boolToUint8(b bool) uint8 {
	if b {
		return 1
	}
	return 0
}

// pow10 以 int64 返回 10^n
func pow10(n int) int64 {
	result := int64(1)
	for range n {
		result *= 10
	}
	return result
}
