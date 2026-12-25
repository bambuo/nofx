package kucoin

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	tradingdomain "nofx/domain/trading"
	"nofx/logger"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shopspring/decimal"
)

// KuCoin Futures API 端点
const (
	kucoinBaseURL          = "https://api-futures.kucoin.com"
	kucoinAccountPath      = "/api/v1/account-overview"
	kucoinPositionPath     = "/api/v1/positions"
	kucoinOrderPath        = "/api/v1/orders"
	kucoinLeveragePath     = "/api/v1/position/margin/leverage"
	kucoinMarginModePath   = "/api/v2/position/changeMarginMode"
	kucoinTickerPath       = "/api/v1/ticker"
	kucoinContractsPath    = "/api/v1/contracts/active"
	kucoinCancelOrderPath  = "/api/v1/orders"
	kucoinStopOrderPath    = "/api/v1/stopOrders"
	kucoinCancelStopPath   = "/api/v1/stopOrders"
	kucoinPositionModePath = "/api/v1/position/margin/auto-deposit-status"
	kucoinFillsPath        = "/api/v1/fills"
	kucoinRecentFillsPath  = "/api/v1/recentFills"
)

// API 通道配置
const (
	kcPartnerID  = "NoFxFutures"
	kcPartnerKey = "d7c05b0c-c81b-4630-8fa8-ca6d049d3aae"
)

// KuCoinTrader 为 KuCoin Futures 实现 types.Trader 接口
type KuCoinTrader struct {
	apiKey     string
	secretKey  string
	passphrase string

	// HTTP 客户端
	httpClient *http.Client

	// 服务器时间偏移（本地 - 服务器），毫秒
	serverTimeOffset int64
	serverTimeMutex  sync.RWMutex

	// 余额缓存
	cachedBalance     *tradingdomain.AccountSnapshot
	balanceCacheTime  time.Time
	balanceCacheMutex sync.RWMutex

	// 仓位缓存
	cachedPositions       []tradingdomain.PositionSnapshot
	positionMarginModes   map[string]tradingdomain.MarginMode
	configuredMarginModes map[string]tradingdomain.MarginMode
	marginConfigMutex     sync.RWMutex
	positionsCacheTime    time.Time
	positionsCacheMutex   sync.RWMutex

	// 合约信息缓存
	contractsCache      map[string]*KuCoinContract
	contractsCacheTime  time.Time
	contractsCacheMutex sync.RWMutex

	// 缓存时长
	cacheDuration time.Duration
}

// KuCoinContract 表示合约信息
type KuCoinContract struct {
	Symbol          string  // Symbol
	BaseCurrency    string  // 基础币种
	Multiplier      float64 // 合约乘数
	LotSize         float64 // 最小下单数量（每张 size）
	TickSize        float64 // 最小价格变动单位
	MaxOrderQty     float64 // 最大下单数量
	MaxLeverage     float64 // 最大杠杆
	MarkPrice       float64 // 当前标记价格
	IsInverse       bool    // 是否为反向合约
	QuoteCurrency   string  // 计价币种
	IndexPriceScale int     // 指数价格小数位
}

// KuCoinResponse 表示 KuCoin API 响应
type KuCoinResponse struct {
	Code string          `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

// NewKuCoinTrader 创建新的 KuCoin 交易员实例
func NewKuCoinTrader(apiKey, secretKey, passphrase string) *KuCoinTrader {
	httpClient := &http.Client{
		Timeout:   30 * time.Second,
		Transport: http.DefaultTransport,
	}

	trader := &KuCoinTrader{
		apiKey:         apiKey,
		secretKey:      secretKey,
		passphrase:     passphrase,
		httpClient:     httpClient,
		cacheDuration:  15 * time.Second,
		contractsCache: make(map[string]*KuCoinContract),
	}

	// 初始化时同步服务器时间
	if err := trader.syncServerTime(); err != nil {
		logger.Warnf("⚠️ 同步 KuCoin 服务器时间失败：%v（首次请求时将重试）", err)
	}

	logger.Infof("✓ KuCoin Futures 交易员已初始化")
	return trader
}

// syncServerTime 获取 KuCoin 服务器时间并计算偏移
func (t *KuCoinTrader) syncServerTime() error {
	resp, err := t.httpClient.Get(kucoinBaseURL + "/api/v1/timestamp")
	if err != nil {
		return fmt.Errorf("failed to get server time: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("failed to read response: %w", err)
	}

	var result struct {
		Code string `json:"code"`
		Data int64  `json:"data"`
	}

	if err := json.Unmarshal(body, &result); err != nil {
		return fmt.Errorf("failed to parse response: %w", err)
	}

	if result.Code != "200000" {
		return fmt.Errorf("server time API error: %s", result.Code)
	}

	serverTime := result.Data
	localTime := time.Now().UnixMilli()
	offset := localTime - serverTime

	t.serverTimeMutex.Lock()
	t.serverTimeOffset = offset
	t.serverTimeMutex.Unlock()

	logger.Infof("✓ KuCoin 时间已同步：offset=%dms（本地 %d - 服务器 %d）", offset, localTime, serverTime)
	return nil
}

// getTimestamp 返回按服务器时间偏移调整后的当前时间戳
func (t *KuCoinTrader) getTimestamp() string {
	t.serverTimeMutex.RLock()
	offset := t.serverTimeOffset
	t.serverTimeMutex.RUnlock()

	// 从本地时间减去偏移得到服务器时间
	timestamp := time.Now().UnixMilli() - offset
	return strconv.FormatInt(timestamp, 10)
}

// sign 生成 KuCoin API 签名
func (t *KuCoinTrader) sign(timestamp, method, requestPath, body string) string {
	// KuCoin 签名算法：base64(HMAC-SHA256(timestamp + method + endpoint + body, secretKey))
	preHash := timestamp + method + requestPath + body
	h := hmac.New(sha256.New, []byte(t.secretKey))
	h.Write([]byte(preHash))
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

// signPassphrase 使用 API v2 对 passphrase 签名
func (t *KuCoinTrader) signPassphrase(passphrase string) string {
	h := hmac.New(sha256.New, []byte(t.secretKey))
	h.Write([]byte(passphrase))
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

// signPartner 生成合作伙伴签名：base64(HMAC-SHA256(timestamp + partner + apiKey, partnerKey))
func (t *KuCoinTrader) signPartner(timestamp string) string {
	preHash := timestamp + kcPartnerID + t.apiKey
	h := hmac.New(sha256.New, []byte(kcPartnerKey))
	h.Write([]byte(preHash))
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

// doRequest 执行 HTTP 请求
func (t *KuCoinTrader) doRequest(method, path string, body any) ([]byte, error) {
	return t.doRequestContext(context.Background(), method, path, body)
}

func (t *KuCoinTrader) doRequestContext(ctx context.Context, method, path string, body any) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var bodyBytes []byte
	var err error

	if body != nil {
		bodyBytes, err = json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("failed to serialize request body: %w", err)
		}
	}

	timestamp := t.getTimestamp()
	signature := t.sign(timestamp, method, path, string(bodyBytes))
	signedPassphrase := t.signPassphrase(t.passphrase)

	req, err := http.NewRequestWithContext(ctx, method, kucoinBaseURL+path, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	// 认证请求头
	req.Header.Set("KC-API-KEY", t.apiKey)
	req.Header.Set("KC-API-SIGN", signature)
	req.Header.Set("KC-API-TIMESTAMP", timestamp)
	req.Header.Set("KC-API-PASSPHRASE", signedPassphrase)
	req.Header.Set("KC-API-KEY-VERSION", "3")
	req.Header.Set("Content-Type", "application/json")

	// 合作伙伴请求头
	req.Header.Set("KC-API-PARTNER", kcPartnerID)
	req.Header.Set("KC-API-PARTNER-SIGN", t.signPartner(timestamp))
	req.Header.Set("KC-API-PARTNER-VERIFY", "true")

	resp, err := t.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	var kcResp KuCoinResponse
	if err := json.Unmarshal(respBody, &kcResp); err != nil {
		return nil, fmt.Errorf("failed to parse response: %w, body: %s", err, string(respBody))
	}

	if kcResp.Code != "200000" {
		// 如果时间戳错误，尝试重新同步服务器时间
		if kcResp.Code == "400002" || strings.Contains(kcResp.Msg, "TIMESTAMP") {
			logger.Warnf("⚠️ KuCoin 时间戳错误，正在重新同步服务器时间...")
			if err := t.syncServerTime(); err != nil {
				logger.Warnf("⚠️ 重新同步服务器时间失败：%v", err)
			}
		}
		return nil, fmt.Errorf("KuCoin API error: code=%s, msg=%s", kcResp.Code, kcResp.Msg)
	}

	return kcResp.Data, nil
}

// convertSymbol 将通用 symbol 转换为 KuCoin 格式
// 例如 BTCUSDT -> XBTUSDTM（KuCoin 用 XBT 表示 BTC）
func (t *KuCoinTrader) convertSymbol(symbol string) string {
	// 移除 USDT 后缀
	base := strings.TrimSuffix(symbol, "USDT")
	// KuCoin 使用 XBT 而非 BTC
	if base == "BTC" {
		base = "XBT"
	}
	return fmt.Sprintf("%sUSDTM", base)
}

// convertSymbolBack 将 KuCoin 格式转回通用 symbol
// 例如 XBTUSDTM -> BTCUSDT
func (t *KuCoinTrader) convertSymbolBack(kcSymbol string) string {
	// 移除 M 后缀
	sym := strings.TrimSuffix(kcSymbol, "M")
	// 将 XBT 转回 BTC
	if after, ok := strings.CutPrefix(sym, "XBT"); ok {
		sym = "BTC" + after
	}
	return sym
}

// getContract 获取合约信息
func (t *KuCoinTrader) getContract(symbol string) (*KuCoinContract, error) {
	return t.getContractContext(context.Background(), symbol)
}

func (t *KuCoinTrader) getContractContext(ctx context.Context, symbol string) (*KuCoinContract, error) {
	kcSymbol := t.convertSymbol(symbol)

	// 检查缓存
	t.contractsCacheMutex.RLock()
	if contract, ok := t.contractsCache[kcSymbol]; ok && time.Since(t.contractsCacheTime) < 5*time.Minute {
		t.contractsCacheMutex.RUnlock()
		return contract, nil
	}
	t.contractsCacheMutex.RUnlock()

	// 获取合约信息
	data, err := t.doRequestContext(ctx, "GET", kucoinContractsPath, nil)
	if err != nil {
		return nil, err
	}

	var contracts []struct {
		Symbol        string  `json:"symbol"`
		BaseCurrency  string  `json:"baseCurrency"`
		Multiplier    float64 `json:"multiplier"`
		LotSize       int64   `json:"lotSize"`
		TickSize      float64 `json:"tickSize"`
		MaxOrderQty   int64   `json:"maxOrderQty"`
		MaxLeverage   int     `json:"maxLeverage"`
		MarkPrice     float64 `json:"markPrice"`
		IsInverse     bool    `json:"isInverse"`
		QuoteCurrency string  `json:"quoteCurrency"`
	}

	if err := json.Unmarshal(data, &contracts); err != nil {
		return nil, err
	}

	// 用所有合约更新缓存
	t.contractsCacheMutex.Lock()
	for _, c := range contracts {
		t.contractsCache[c.Symbol] = &KuCoinContract{
			Symbol:        c.Symbol,
			BaseCurrency:  c.BaseCurrency,
			Multiplier:    c.Multiplier,
			LotSize:       float64(c.LotSize),
			TickSize:      c.TickSize,
			MaxOrderQty:   float64(c.MaxOrderQty),
			MaxLeverage:   float64(c.MaxLeverage),
			MarkPrice:     c.MarkPrice,
			IsInverse:     c.IsInverse,
			QuoteCurrency: c.QuoteCurrency,
		}
	}
	t.contractsCacheTime = time.Now()
	t.contractsCacheMutex.Unlock()

	// 返回请求的合约
	t.contractsCacheMutex.RLock()
	contract, ok := t.contractsCache[kcSymbol]
	t.contractsCacheMutex.RUnlock()

	if !ok {
		return nil, fmt.Errorf("contract info not found: %s", kcSymbol)
	}

	return contract, nil
}

// quantityToLots 将数量（基础资产）转换为张数
func (t *KuCoinTrader) quantityToLots(symbol string, quantity float64) (int64, error) {
	contract, err := t.getContract(symbol)
	if err != nil {
		return 0, err
	}

	lotsInt, err := floorLots(quantity, contract.Multiplier)
	if err != nil {
		return 0, err
	}

	// 检查最大下单数量
	if contract.MaxOrderQty > 0 && float64(lotsInt) > contract.MaxOrderQty {
		logger.Infof("⚠️ KuCoin 订单数量 %d 超过上限 %d，降至上限", lotsInt, int64(contract.MaxOrderQty))
		lotsInt = int64(contract.MaxOrderQty)
	}

	return lotsInt, nil
}

// KuCoin 按整数张交易。绝不向上舍入超过请求的风险金额。
func floorLots(quantity, multiplier float64) (int64, error) {
	if !(quantity > 0) || !(multiplier > 0) || math.IsNaN(quantity) || math.IsInf(quantity, 0) || math.IsNaN(multiplier) || math.IsInf(multiplier, 0) {
		return 0, fmt.Errorf("invalid quantity %v or contract multiplier %v", quantity, multiplier)
	}
	precision, err := tradingdomain.NewPrecisionFromStep(decimal.NewFromFloat(multiplier))
	if err != nil {
		return 0, fmt.Errorf("invalid contract multiplier %v", multiplier)
	}
	aligned := precision.Align(decimal.NewFromFloat(quantity), tradingdomain.RoundDown)
	lots := aligned.Div(decimal.NewFromFloat(multiplier)).IntPart()
	if lots <= 0 {
		return 0, fmt.Errorf("quantity %v is below one contract of %v", quantity, multiplier)
	}
	return lots, nil
}
