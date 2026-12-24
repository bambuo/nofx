package lighter

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"nofx/logger"
	"strconv"
	"strings"
	"time"

	"github.com/elliottech/lighter-go/types"
	"github.com/shopspring/decimal"
	tradertypes "nofx/trader/types"
)

func (t *LighterTraderV2) OpenLong(symbol string, quantity float64, leverage int) (map[string]any, error) {
	return t.openPosition(symbol, quantity, leverage, "long")
}

func (t *LighterTraderV2) OpenShort(symbol string, quantity float64, leverage int) (map[string]any, error) {
	return t.openPosition(symbol, quantity, leverage, "short")
}

func (t *LighterTraderV2) openPosition(symbol string, quantity float64, leverage int, side string) (map[string]any, error) {
	market, err := t.getMarketInfo(symbol)
	if err != nil {
		return nil, err
	}
	if _, err := scaledQuantity(quantity, market.SizeDecimals); err != nil {
		return nil, err
	}
	if err := t.CancelAllOrders(symbol); err != nil {
		return nil, fmt.Errorf("cancel old pending orders before opening %s: %w", symbol, err)
	}
	if err := t.SetLeverage(symbol, leverage); err != nil {
		logger.Warnf("Failed to set leverage: %v", err)
	}
	result, err := t.CreateOrder(symbol, side == "short", quantity, 0, "market", false)
	if err != nil {
		return result, fmt.Errorf("open %s: %w", side, err)
	}
	result["symbol"] = symbol
	result["side"] = side
	if result["executedQty"].(float64) <= 0 {
		return result, fmt.Errorf("open %s order %v ended %v without a fill", side, result["orderId"], result["status"])
	}
	result["price"] = result["avgPrice"]
	return result, nil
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

func (t *LighterTraderV2) CloseLong(symbol string, quantity float64) (map[string]any, error) {
	return t.closePosition(symbol, quantity, "long")
}

func (t *LighterTraderV2) CloseShort(symbol string, quantity float64) (map[string]any, error) {
	return t.closePosition(symbol, quantity, "short")
}

// CreateOrder 创建订单（市价或限价）—— 使用官方 SDK 签名
func (t *LighterTraderV2) CreateOrder(symbol string, isAsk bool, quantity float64, price float64, orderType string, reduceOnly bool) (map[string]any, error) {
	if t.txClient == nil {
		return nil, fmt.Errorf("TxClient not initialized")
	}

	// 获取市场信息（包含 market_id 和精度）
	marketInfo, err := t.getMarketInfo(symbol)
	if err != nil {
		return nil, fmt.Errorf("failed to get market info: %w", err)
	}
	marketIndex := int64(marketInfo.MarketID)

	clientOrderIndex := nextClientOrderIndex()

	var orderTypeValue uint8 = 0 // 0=限价，1=市价
	if orderType == "market" {
		orderTypeValue = 1
	}

	// 使用 API 返回的动态精度将数量转换为 LIGHTER base_amount 格式
	baseAmount, err := scaledQuantity(quantity, marketInfo.SizeDecimals)
	if err != nil {
		return nil, err
	}
	logger.Infof("🔸 Using size precision: %d decimals, quantity=%.4f → baseAmount=%d",
		marketInfo.SizeDecimals, quantity, baseAmount)

	// 根据订单类型设置价格
	priceValue := uint32(0)
	if orderType == "limit" {
		priceValue = uint32(price * float64(pow10(marketInfo.PriceDecimals)))
		logger.Infof("🔸 LIMIT order - Price: %.2f (precision: %d decimals)", price, marketInfo.PriceDecimals)
	} else {
		// 市价单 —— Price 字段用作价格保护（滑点限制）
		// 并非成交价！将其设得更宽以允许订单成交。
		marketPrice, err := t.GetMarketPrice(symbol)
		if err != nil {
			return nil, fmt.Errorf("failed to get market price: %w", err)
		}

		// BUY：将价格保护设在市场价之上（允许最高以市价的 105% 买入）
		// SELL：将价格保护设在市场价之下（允许最低以市价的 95% 卖出）
		var protectedPrice float64
		if isAsk {
			// 卖出：最低接受市场价的 95%
			protectedPrice = marketPrice * 0.95
			logger.Infof("🔸 MARKET SELL order - Price protection: %.2f (95%% of market %.2f, precision: %d decimals)",
				protectedPrice, marketPrice, marketInfo.PriceDecimals)
		} else {
			// 买入：最高接受市场价的 105%
			protectedPrice = marketPrice * 1.05
			logger.Infof("🔸 MARKET BUY order - Price protection: %.2f (105%% of market %.2f, precision: %d decimals)",
				protectedPrice, marketPrice, marketInfo.PriceDecimals)
		}
		priceValue = uint32(protectedPrice * float64(pow10(marketInfo.PriceDecimals)))
	}

	// 根据订单类型设置 TimeInForce 和 Expiry
	// 市价单必须使用 TimeInForce=0（ImmediateOrCancel）
	// 限价单使用 TimeInForce=1（GoodTillTime）
	var orderExpiry int64 = 0
	var timeInForce uint8 = 0 // 默认：市价单为 ImmediateOrCancel

	if orderType == "limit" {
		timeInForce = 1 // 限价单为 GoodTillTime
		orderExpiry = time.Now().Add(7 * 24 * time.Hour).UnixMilli()
	}

	// 设置 reduceOnly 标志
	var reduceOnlyValue uint8 = 0
	if reduceOnly {
		reduceOnlyValue = 1
	}

	txReq := &types.CreateOrderTxReq{
		MarketIndex:      marketIndex,
		ClientOrderIndex: clientOrderIndex,
		BaseAmount:       baseAmount,
		Price:            priceValue,
		IsAsk:            boolToUint8(isAsk),
		Type:             orderTypeValue,
		TimeInForce:      timeInForce,
		ReduceOnly:       reduceOnlyValue,
		TriggerPrice:     0,
		OrderExpiry:      orderExpiry,
	}

	// 使用 SDK 签名交易（nonce 将自动获取）
	// 必须提供 FromAccountIndex 和 ApiKeyIndex，nonce 自动获取才能工作
	nonce := int64(-1) // -1 表示自动获取
	apiKeyIdx := t.apiKeyIndex
	tx, err := t.txClient.GetCreateOrderTransaction(txReq, &types.TransactOpts{
		FromAccountIndex: &t.accountIndex,
		ApiKeyIndex:      &apiKeyIdx,
		Nonce:            &nonce,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to sign order: %w", err)
	}

	// 从 SDK 获取 tx_info（使用 json.Marshal，对 []byte 生成 base64）
	txInfo, err := tx.GetTxInfo()
	if err != nil {
		return nil, fmt.Errorf("failed to get tx info: %w", err)
	}

	// 调试：记录 tx_info 内容
	logger.Debugf("tx_type: %d, tx_info: %s", tx.GetTxType(), txInfo)

	// 即使 sendTx 丢失响应，已签名的 client index 仍可使用。
	submittedQty := decimal.New(baseAmount, -int32(marketInfo.SizeDecimals)).InexactFloat64()
	orderResp, err := t.submitOrder(int(tx.GetTxType()), txInfo)
	if err != nil {
		if errors.Is(err, errSubmissionUnknown) {
			return map[string]any{"client_order_index": clientOrderIndex, "quantity": submittedQty, "status": "pending_confirmation"}, fmt.Errorf("client_order_index %d: %w", clientOrderIndex, err)
		}
		return nil, fmt.Errorf("failed to submit order: %w", err)
	}

	side := "buy"
	if isAsk {
		side = "sell"
	}
	logger.Infof("LIGHTER order submitted: %s %s qty=%.4f", symbol, side, quantity)

	orderResp["client_order_index"] = clientOrderIndex
	orderResp["quantity"] = submittedQty
	order, err := t.awaitOrder(marketInfo.MarketID, clientOrderIndex, orderType == "market")
	if err != nil {
		return orderResp, fmt.Errorf("submitted %s tx %v, client_order_index %d: %w; reconcile before retrying", symbol, orderResp["tx_hash"], clientOrderIndex, err)
	}
	fill, err := order.fillDetails()
	if err != nil {
		return orderResp, fmt.Errorf("order %d: %w", order.OrderIndex, err)
	}
	if fill.ExecutedQty > orderResp["quantity"].(float64) {
		return orderResp, fmt.Errorf("order %d exceeds submitted size", order.OrderIndex)
	}
	if orderType == "market" && fill.ExecutedQty > 0 {
		fill.Status = "FILLED"
		if fill.ExecutedQty < orderResp["quantity"].(float64) {
			fill.Status = "PARTIALLY_FILLED"
		}
	}
	orderResp["orderId"] = fill.OrderID
	orderResp["order_index"] = order.OrderIndex
	orderResp["status"] = fill.Status
	orderResp["executedQty"] = fill.ExecutedQty
	orderResp["avgPrice"] = fill.AvgPrice
	return orderResp, nil
}

// SendTxResponse 发送交易响应
type SendTxResponse struct {
	Code                   int            `json:"code"`
	Message                string         `json:"message"`
	TxHash                 string         `json:"tx_hash"`
	PredictedExecutionTime int64          `json:"predicted_execution_time_ms"`
	Data                   map[string]any `json:"data"`
}

// CreateOrderTxInfoAPI 带 CamelCase JSON 标签（匹配 SDK）和十六进制签名的订单交易信息
type CreateOrderTxInfoAPI struct {
	AccountIndex     int64  `json:"AccountIndex"`
	ApiKeyIndex      uint8  `json:"ApiKeyIndex"`
	MarketIndex      uint8  `json:"MarketIndex"`
	ClientOrderIndex int64  `json:"ClientOrderIndex"`
	BaseAmount       int64  `json:"BaseAmount"`
	Price            uint32 `json:"Price"`
	IsAsk            uint8  `json:"IsAsk"`
	Type             uint8  `json:"Type"`
	TimeInForce      uint8  `json:"TimeInForce"`
	ReduceOnly       uint8  `json:"ReduceOnly"`
	TriggerPrice     uint32 `json:"TriggerPrice"`
	OrderExpiry      int64  `json:"OrderExpiry"`
	ExpiredAt        int64  `json:"ExpiredAt"`
	Nonce            int64  `json:"Nonce"`
	Sig              string `json:"Sig"` // 十六进制编码签名（字符串）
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

// submitOrder 使用 multipart/form-data 向 LIGHTER API 提交已签名订单
func (t *LighterTraderV2) submitOrder(txType int, txInfo string) (map[string]any, error) {
	// 构建 multipart 表单数据（Lighter API 要求 form-data，而非 JSON）
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)

	// 添加 tx_type 字段
	if err := writer.WriteField("tx_type", strconv.Itoa(txType)); err != nil {
		return nil, fmt.Errorf("failed to write tx_type: %w", err)
	}

	// 添加 tx_info 字段
	if err := writer.WriteField("tx_info", txInfo); err != nil {
		return nil, fmt.Errorf("failed to write tx_info: %w", err)
	}

	// 添加 price_protection 字段（false = 使用 Price 字段作为滑点保护）
	if err := writer.WriteField("price_protection", "false"); err != nil {
		return nil, fmt.Errorf("failed to write price_protection: %w", err)
	}

	// 关闭 multipart writer
	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("failed to close multipart writer: %w", err)
	}

	// 向 /api/v1/sendTx 发送 POST 请求
	endpoint := fmt.Sprintf("%s/api/v1/sendTx", t.baseURL)
	httpReq, err := http.NewRequest("POST", endpoint, &body)
	if err != nil {
		return nil, err
	}

	httpReq.Header.Set("Content-Type", writer.FormDataContentType())

	resp, err := t.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errSubmissionUnknown, err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errSubmissionUnknown, err)
	}
	var sendResp SendTxResponse
	if resp.StatusCode >= 500 || resp.StatusCode == http.StatusRequestTimeout || json.Unmarshal(respBody, &sendResp) != nil || sendResp.Code == 0 || (resp.StatusCode != http.StatusOK && sendResp.Code == 200) {
		return nil, fmt.Errorf("%w (HTTP %d)", errSubmissionUnknown, resp.StatusCode)
	}
	// 记录完整响应以供调试
	logger.Debugf("API response: %s", string(respBody))

	// 检查响应码
	if sendResp.Code != 200 {
		// 为签名错误提供更具体的错误消息
		// 代码 21120：无效签名（订单提交）
		// 代码 29500：内部服务器错误：无效签名（已认证 GET API）
		if (sendResp.Code == 21120 || sendResp.Code == 29500) && strings.Contains(sendResp.Message, "invalid signature") {
			if !t.apiKeyValid {
				return nil, fmt.Errorf("API Key MISMATCH (code %d): The API key stored in NOFX does not match the one registered on Lighter. Please update your Lighter API key in Exchange settings at app.lighter.xyz", sendResp.Code)
			}
			return nil, fmt.Errorf("API Key signature invalid (code %d): Please verify your Lighter API Key in Exchange settings matches the key registered at app.lighter.xyz", sendResp.Code)
		}
		return nil, fmt.Errorf("failed to submit order (code %d): %s", sendResp.Code, sendResp.Message)
	}

	// 提取交易哈希和订单 ID
	// tx_hash 位于响应顶层，不在 data 中
	txHash := sendResp.TxHash
	if txHash == "" {
		// 如存在则回退到 data.tx_hash
		if th, ok := sendResp.Data["tx_hash"].(string); ok {
			txHash = th
		}
	}

	logger.Infof("✓ Order submitted to LIGHTER - tx_hash: %s", txHash)

	result := map[string]any{
		"tx_hash": txHash,
		"status":  "submitted",
		"orderId": txHash, // 初始将 tx_hash 用作 orderId
	}

	return result, nil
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
		logger.Infof("⚠️  Failed to get market info from API, using hardcoded mapping: %v", err)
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

	logger.Infof("✓ Retrieved %d active markets from Lighter", len(markets))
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
		logger.Infof("✓ Using hardcoded market index: %s -> %d", symbol, index)
		return index, nil
	}

	return 0, fmt.Errorf("unknown market symbol: %s (try fetching market list)", symbol)
}

// SetLeverage 设置杠杆（实现 Trader 接口）
// Lighter 使用 InitialMarginFraction 表示杠杆：
//   - InitialMarginFraction = (100 / leverage) * 100（以百分比 * 100 存储）
//   - 例如 5x 杠杆 = 20% 保证金 = API 中的 2000
//   - 例如 20x 杠杆 = 5% 保证金 = API 中的 500
func (t *LighterTraderV2) SetLeverage(symbol string, leverage int) error {
	if t.txClient == nil {
		return fmt.Errorf("TxClient not initialized")
	}

	// 校验杠杆范围（通常最大 1x 到 50x）
	if leverage < 1 || leverage > 50 {
		return fmt.Errorf("leverage must be between 1 and 50, got %d", leverage)
	}

	// 获取市场信息（包含 market_id）
	marketInfo, err := t.getMarketInfo(symbol)
	if err != nil {
		return fmt.Errorf("failed to get market info: %w", err)
	}
	marketIndex := int64(marketInfo.MarketID)

	// 根据杠杆计算 InitialMarginFraction
	// 计算公式：leverage = 100 / margin_fraction_percent
	// 计算公式：margin_fraction_percent = 100 / leverage
	// API 值 = margin_fraction_percent * 100
	marginFractionPercent := 100.0 / float64(leverage)
	initialMarginFraction := uint16(marginFractionPercent * 100) // e.g., 5x => 20% => 2000

	logger.Infof("⚙️  Setting leverage: %s = %dx (margin_fraction=%.2f%%, API value=%d)",
		symbol, leverage, marginFractionPercent, initialMarginFraction)

	// 构建 UpdateLeverage 请求
	txReq := &types.UpdateLeverageTxReq{
		MarketIndex:           marketIndex,
		InitialMarginFraction: initialMarginFraction,
		MarginMode:            0, // 0 = 全仓保证金（默认）
	}

	// 使用 SDK 签名交易
	nonce := int64(-1) // 自动获取 nonce
	tx, err := t.txClient.GetUpdateLeverageTransaction(txReq, &types.TransactOpts{
		Nonce: &nonce,
	})
	if err != nil {
		return fmt.Errorf("failed to sign leverage transaction: %w", err)
	}

	// 从 SDK 获取 tx_info
	txInfo, err := tx.GetTxInfo()
	if err != nil {
		return fmt.Errorf("failed to get tx info: %w", err)
	}

	// 提交到 Lighter API（复用可处理任意交易类型的 submitOrder）
	result, err := t.submitOrder(int(tx.GetTxType()), txInfo)
	if err != nil {
		return fmt.Errorf("failed to submit leverage transaction: %w", err)
	}

	logger.Infof("✓ Leverage set successfully: %s = %dx (tx_hash: %v)", symbol, leverage, result["tx_hash"])
	return nil
}

// SetMarginMode 设置保证金模式（实现 Trader 接口）
// Lighter 使用同时包含杠杆和保证金模式的 UpdateLeverage 交易
// MarginMode：0 = 全仓，1 = 逐仓
func (t *LighterTraderV2) SetMarginMode(symbol string, isCrossMargin bool) error {
	if t.txClient == nil {
		return fmt.Errorf("TxClient not initialized")
	}

	// 获取市场信息
	marketInfo, err := t.getMarketInfo(symbol)
	if err != nil {
		return fmt.Errorf("failed to get market info: %w", err)
	}
	marketIndex := int64(marketInfo.MarketID)

	// 确定保证金模式值
	var marginMode uint8 = 0 // cross
	modeStr := "cross"
	if !isCrossMargin {
		marginMode = 1 // isolated
		modeStr = "isolated"
	}

	// 获取当前仓位以保留杠杆，无仓位时使用默认 10x
	var initialMarginFraction uint16 = 1000 // 默认 10x 杠杆（10% 保证金 = 1000）
	pos, err := t.GetPosition(symbol)
	if err == nil && pos != nil && pos.Leverage > 0 {
		// 根据当前杠杆计算 InitialMarginFraction
		marginFractionPercent := 100.0 / pos.Leverage
		initialMarginFraction = uint16(marginFractionPercent * 100)
	}

	logger.Infof("⚙️  Setting margin mode: %s = %s (margin_mode=%d, preserving leverage)", symbol, modeStr, marginMode)

	// 构建 UpdateLeverage 请求（同时更新保证金模式）
	txReq := &types.UpdateLeverageTxReq{
		MarketIndex:           marketIndex,
		InitialMarginFraction: initialMarginFraction,
		MarginMode:            marginMode,
	}

	// 签名交易
	nonce := int64(-1)
	tx, err := t.txClient.GetUpdateLeverageTransaction(txReq, &types.TransactOpts{
		Nonce: &nonce,
	})
	if err != nil {
		return fmt.Errorf("failed to sign margin mode transaction: %w", err)
	}

	// 获取 tx_info
	txInfo, err := tx.GetTxInfo()
	if err != nil {
		return fmt.Errorf("failed to get tx info: %w", err)
	}

	// 提交到 Lighter API
	result, err := t.submitOrder(int(tx.GetTxType()), txInfo)
	if err != nil {
		return fmt.Errorf("failed to submit margin mode transaction: %w", err)
	}

	logger.Infof("✓ Margin mode set successfully: %s = %s (tx_hash: %v)", symbol, modeStr, result["tx_hash"])
	return nil
}

// CreateStopOrder 创建带 TriggerPrice 的止损或止盈单
// 订单类型："stop_loss"（type=2）、"take_profit"（type=4）
func (t *LighterTraderV2) CreateStopOrder(symbol string, isAsk bool, quantity float64, triggerPrice float64, orderType string) (map[string]any, error) {
	if t.txClient == nil {
		return nil, fmt.Errorf("TxClient not initialized")
	}

	// 获取市场信息（包含 market_id 和精度）
	marketInfo, err := t.getMarketInfo(symbol)
	if err != nil {
		return nil, fmt.Errorf("failed to get market info: %w", err)
	}
	marketIndex := int64(marketInfo.MarketID)

	// 构建订单请求
	clientOrderIndex := nextClientOrderIndex()

	// 订单类型：StopLossOrder=2，TakeProfitOrder=4
	var orderTypeValue uint8 = 2 // 默认：StopLossOrder
	if orderType == "take_profit" {
		orderTypeValue = 4 // TakeProfitOrder
	}

	// 使用动态精度将数量转换为基础数量
	baseAmount, err := scaledQuantity(quantity, marketInfo.SizeDecimals)
	if err != nil {
		return nil, err
	}

	// TriggerPrice：使用 API 返回的动态价格精度
	triggerPriceValue := uint32(triggerPrice * float64(pow10(marketInfo.PriceDecimals)))

	// 对于止损单，Price 应设为合理的执行价格
	// 止损卖出：价格略低于触发价（触发价的 95%）
	// 止盈卖出：价格略低于触发价（触发价的 95%）
	// 止损买入：价格略高于触发价（触发价的 105%）
	// 止盈买入：价格略高于触发价（触发价的 105%）
	var priceValue uint32
	if isAsk {
		// 卖单 —— 将价格设为触发价的 95% 以确保执行
		priceValue = uint32(triggerPrice * 0.95 * float64(pow10(marketInfo.PriceDecimals)))
	} else {
		// 买单 —— 将价格设为触发价的 105% 以确保执行
		priceValue = uint32(triggerPrice * 1.05 * float64(pow10(marketInfo.PriceDecimals)))
	}

	// 止损单必须使用 ImmediateOrCancel (0) 并设置 expiry
	// Lighter SDK 校验：StopLossOrder/TakeProfitOrder 要求 TimeInForce=0（ImmediateOrCancel）
	orderExpiry := time.Now().Add(30 * 24 * time.Hour).UnixMilli() // 30 天

	txReq := &types.CreateOrderTxReq{
		MarketIndex:      marketIndex,
		ClientOrderIndex: clientOrderIndex,
		BaseAmount:       baseAmount,
		Price:            priceValue,
		IsAsk:            boolToUint8(isAsk),
		Type:             orderTypeValue,
		TimeInForce:      0, // ImmediateOrCancel —— 止损/止盈单必需！
		ReduceOnly:       1, // 止损单应为只减仓
		TriggerPrice:     triggerPriceValue,
		OrderExpiry:      orderExpiry,
	}

	// 签名交易
	nonce := int64(-1)
	tx, err := t.txClient.GetCreateOrderTransaction(txReq, &types.TransactOpts{
		Nonce: &nonce,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to sign stop order: %w", err)
	}

	// 获取 tx_info
	txInfo, err := tx.GetTxInfo()
	if err != nil {
		return nil, fmt.Errorf("failed to get tx info: %w", err)
	}

	logger.Debugf("stop order - type: %d, trigger: %.2f, price: %.2f, isAsk: %v", orderTypeValue, triggerPrice, float64(priceValue)/100, isAsk)

	// 提交订单
	orderResp, err := t.submitOrder(int(tx.GetTxType()), txInfo)
	if err != nil {
		if errors.Is(err, errSubmissionUnknown) {
			return nil, &pendingProtectionError{clientOrderIndex, err}
		}
		return nil, fmt.Errorf("failed to submit stop order: %w", err)
	}

	side := "buy"
	if isAsk {
		side = "sell"
	}
	logger.Infof("✓ LIGHTER %s order created: %s %s qty=%.4f trigger=%.2f", orderType, symbol, side, quantity, triggerPrice)

	return orderResp, nil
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

// GetOpenOrders 获取指定交易对象的全部挂单
func (t *LighterTraderV2) GetOpenOrders(symbol string) ([]tradertypes.OpenOrder, error) {
	// 从 Lighter API 获取活跃订单
	activeOrders, err := t.GetActiveOrders(symbol)
	if err != nil {
		return nil, fmt.Errorf("failed to get active orders: %w", err)
	}

	var result []tradertypes.OpenOrder
	for _, order := range activeOrders {
		// 转换方向：Lighter 使用 is_ask（true=卖出，false=买入）
		side := "BUY"
		if order.IsAsk {
			side = "SELL"
		}

		// 根据 Lighter 的 type 字段确定订单类型
		orderType := "LIMIT"
		if order.Type == "market" {
			orderType = "MARKET"
		} else if protectiveType(order.Type) == "stop_loss" {
			orderType = "STOP_MARKET"
		} else if protectiveType(order.Type) == "take_profit" {
			orderType = "TAKE_PROFIT_MARKET"
		}

		// 根据订单方向和只减仓标志确定仓位方向
		positionSide := "LONG"
		if order.ReduceOnly {
			// 只减仓订单的仓位方向与订单方向相反
			if side == "BUY" {
				positionSide = "SHORT" // 买入平空
			} else {
				positionSide = "LONG" // 卖出平多
			}
		} else {
			// 对于开仓订单
			if side == "SELL" {
				positionSide = "SHORT"
			}
		}

		// 从字符串字段解析价格和数量
		price, _ := strconv.ParseFloat(order.Price, 64)
		quantity, _ := strconv.ParseFloat(order.RemainingBaseAmount, 64)
		if quantity == 0 {
			quantity, _ = strconv.ParseFloat(order.InitialBaseAmount, 64)
		}
		triggerPrice, _ := strconv.ParseFloat(order.TriggerPrice, 64)

		openOrder := tradertypes.OpenOrder{
			OrderID:      order.OrderID,
			Symbol:       symbol,
			Side:         side,
			PositionSide: positionSide,
			Type:         orderType,
			Price:        price,
			StopPrice:    triggerPrice,
			Quantity:     quantity,
			Status:       "NEW",
		}
		result = append(result, openOrder)
	}

	logger.Infof("✓ LIGHTER GetOpenOrders: found %d open orders for %s", len(result), symbol)
	return result, nil
}

// PlaceLimitOrder 为网格交易实现 GridTrader 接口
// 按指定价格下限价单
func (t *LighterTraderV2) PlaceLimitOrder(req *tradertypes.LimitOrderRequest) (*tradertypes.LimitOrderResult, error) {
	if t.txClient == nil {
		return nil, fmt.Errorf("TxClient not initialized")
	}

	// 判断是否为卖出（ask）订单
	isAsk := req.Side == "SELL"

	logger.Infof("📝 LIGHTER placing limit order: %s %s @ %.4f, qty=%.4f, leverage=%dx",
		req.Symbol, req.Side, req.Price, req.Quantity, req.Leverage)

	// 下单前设置杠杆（对网格交易很重要）
	if req.Leverage > 0 {
		if err := t.SetLeverage(req.Symbol, req.Leverage); err != nil {
			logger.Warnf("⚠️  Failed to set leverage: %v (continuing with current leverage)", err)
		}
	}

	// 使用现有 CreateOrder 函数创建限价单
	orderResult, err := t.CreateOrder(req.Symbol, isAsk, req.Quantity, req.Price, "limit", req.ReduceOnly)
	if err != nil {
		index, _ := orderResult["client_order_index"].(int64)
		if index > 0 {
			return &tradertypes.LimitOrderResult{ClientID: req.ClientID, ClientOrderIndex: index, Symbol: req.Symbol, Side: req.Side, Price: req.Price, Quantity: orderResult["quantity"].(float64), Status: "PENDING_CONFIRMATION"}, err
		}
		return nil, fmt.Errorf("failed to place limit order: %w", err)
	}

	orderID := orderResult["orderId"].(string)

	logger.Infof("✓ LIGHTER limit order placed: %s %s @ %.4f, OrderID: %s",
		req.Symbol, req.Side, req.Price, orderID)

	return &tradertypes.LimitOrderResult{
		OrderID:          orderID,
		ClientID:         req.ClientID,
		Symbol:           req.Symbol,
		Side:             req.Side,
		PositionSide:     req.PositionSide,
		Price:            req.Price,
		Quantity:         orderResult["quantity"].(float64),
		ClientOrderIndex: orderResult["client_order_index"].(int64),
		ExecutedQty:      orderResult["executedQty"].(float64),
		AvgPrice:         orderResult["avgPrice"].(float64),
		Status:           orderResult["status"].(string),
	}, nil
}
