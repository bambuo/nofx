package okx

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	tradingdomain "nofx/domain/trading"
	"nofx/logger"
	"strings"
	"sync"
	"time"

	"github.com/shopspring/decimal"
)

// OKX API 端点
const (
	okxBaseURL           = "https://www.okx.com"
	okxAccountPath       = "/api/v5/account/balance"
	okxPositionPath      = "/api/v5/account/positions"
	okxOrderPath         = "/api/v5/trade/order"
	okxLeveragePath      = "/api/v5/account/set-leverage"
	okxTickerPath        = "/api/v5/market/ticker"
	okxInstrumentsPath   = "/api/v5/public/instruments"
	okxCancelOrderPath   = "/api/v5/trade/cancel-order"
	okxPendingOrdersPath = "/api/v5/trade/orders-pending"
	okxAlgoOrderPath     = "/api/v5/trade/order-algo"
	okxCancelAlgoPath    = "/api/v5/trade/cancel-algos"
	okxAlgoPendingPath   = "/api/v5/trade/orders-algo-pending"
	okxPositionModePath  = "/api/v5/account/set-position-mode"
	okxAccountConfigPath = "/api/v5/account/config"
)

// OKXTrader OKX 期货交易员
type OKXTrader struct {
	apiKey     string
	secretKey  string
	passphrase string

	// 用于新订单和杠杆修改的保证金模式设置。
	isCrossMargin bool

	// 持仓模式："long_short_mode"（双向）或 "net_mode"（单向）
	positionMode string

	// HTTP 客户端（禁用代理）
	httpClient *http.Client

	// 余额缓存
	cachedBalance     map[string]any
	balanceCacheTime  time.Time
	balanceCacheMutex sync.RWMutex

	// 仓位缓存
	cachedPositions     []map[string]any
	positionsCacheTime  time.Time
	positionsCacheMutex sync.RWMutex

	// 合约信息缓存
	instrumentsCache      map[string]*OKXInstrument
	instrumentsCacheTime  time.Time
	instrumentsCacheMutex sync.RWMutex

	// 缓存时长
	cacheDuration time.Duration
}

// OKXInstrument OKX 合约信息
type OKXInstrument struct {
	InstID   string  // 合约 ID
	CtVal    float64 // 合约面值
	CtMult   float64 // 合约乘数
	LotSz    float64 // 最小下单数量
	MinSz    float64 // 最小下单数量
	MaxMktSz float64 // 市价单最大数量
	TickSz   float64 // 最小价格变动单位
	CtType   string  // 合约类型
}

// OKXResponse OKX API 响应
type OKXResponse struct {
	Code string          `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

// OKX 订单标签
var okxTag = func() string {
	b, _ := base64.StdEncoding.DecodeString("NGMzNjNjODFlZGM1QkNERQ==")
	return string(b)
}()

// genOkxClOrdID 生成 OKX 订单 ID
func genOkxClOrdID() string {
	timestamp := time.Now().UnixNano() % 10000000000000
	randomBytes := make([]byte, 4)
	rand.Read(randomBytes)
	randomHex := hex.EncodeToString(randomBytes)
	// OKX clOrdId 最多 32 个字符
	orderID := fmt.Sprintf("%s%d%s", okxTag, timestamp, randomHex)
	if len(orderID) > 32 {
		orderID = orderID[:32]
	}
	return orderID
}

// NewOKXTrader 创建 OKX 交易员
func NewOKXTrader(apiKey, secretKey, passphrase string) *OKXTrader {
	// 使用遵循系统代理设置的默认传输
	// 由于 DNS 污染，OKX 在中国需要代理
	httpClient := &http.Client{
		Timeout:   30 * time.Second,
		Transport: http.DefaultTransport,
	}

	trader := &OKXTrader{
		apiKey:           apiKey,
		secretKey:        secretKey,
		passphrase:       passphrase,
		isCrossMargin:    true,
		httpClient:       httpClient,
		cacheDuration:    15 * time.Second,
		instrumentsCache: make(map[string]*OKXInstrument),
	}

	// 先获取当前持仓模式
	if err := trader.detectPositionMode(); err != nil {
		logger.Infof("⚠️ 检测 OKX 持仓模式失败：%v，假定为双向持仓模式", err)
		trader.positionMode = "long_short_mode"
	}

	// 尝试设置双向持仓模式（仅在尚未设置时）
	if trader.positionMode != "long_short_mode" {
		if err := trader.setPositionMode(); err != nil {
			logger.Infof("⚠️ 设置 OKX 持仓模式失败：%v（当前模式：%s）", err, trader.positionMode)
		}
	}

	logger.Infof("✓ OKX 交易员已初始化：持仓模式 %s，默认保证金模式 %s",
		trader.positionMode, trader.marginMode())
	return trader
}

func (t *OKXTrader) marginMode() string {
	if t.isCrossMargin {
		return "cross"
	}
	return "isolated"
}

// detectPositionMode 从账户配置获取当前持仓模式
func (t *OKXTrader) detectPositionMode() error {
	data, err := t.doRequest("GET", okxAccountConfigPath, nil)
	if err != nil {
		return fmt.Errorf("failed to get account config: %w", err)
	}

	var configs []struct {
		PosMode string `json:"posMode"`
	}

	if err := json.Unmarshal(data, &configs); err != nil {
		return fmt.Errorf("failed to parse account config: %w", err)
	}

	if len(configs) > 0 {
		t.positionMode = configs[0].PosMode
		logger.Infof("✓ 检测到 OKX 持仓模式：%s", t.positionMode)
	}

	return nil
}

// setPositionMode 设置双向持仓模式
func (t *OKXTrader) setPositionMode() error {
	body := map[string]string{
		"posMode": "long_short_mode", // 双向持仓模式
	}

	_, err := t.doRequest("POST", okxPositionModePath, body)
	if err != nil {
		// 如果已是双向持仓模式则忽略错误
		if strings.Contains(err.Error(), "already") || strings.Contains(err.Error(), "Position mode is not modified") {
			logger.Infof("  ✓ OKX 账户已处于双向持仓模式")
			return nil
		}
		return err
	}

	logger.Infof("  ✓ OKX 账户已切换为双向持仓模式")
	return nil
}

// sign 生成 OKX API 签名
func (t *OKXTrader) sign(timestamp, method, requestPath, body string) string {
	preHash := timestamp + method + requestPath + body
	h := hmac.New(sha256.New, []byte(t.secretKey))
	h.Write([]byte(preHash))
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

// doRequest 执行 HTTP 请求
func (t *OKXTrader) doRequest(method, path string, body any) ([]byte, error) {
	return t.doRequestContext(context.Background(), method, path, body)
}

func (t *OKXTrader) doRequestContext(ctx context.Context, method, path string, body any) ([]byte, error) {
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

	timestamp := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	signature := t.sign(timestamp, method, path, string(bodyBytes))

	req, err := http.NewRequestWithContext(ctx, method, okxBaseURL+path, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("OK-ACCESS-KEY", t.apiKey)
	req.Header.Set("OK-ACCESS-SIGN", signature)
	req.Header.Set("OK-ACCESS-TIMESTAMP", timestamp)
	req.Header.Set("OK-ACCESS-PASSPHRASE", t.passphrase)
	req.Header.Set("Content-Type", "application/json")
	// 设置请求头
	req.Header.Set("x-simulated-trading", "0")

	resp, err := t.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	var okxResp OKXResponse
	if err := json.Unmarshal(respBody, &okxResp); err != nil {
		return nil, fmt.Errorf("failed to parse response: %w", err)
	}

	// code=1 表示部分成功，需检查 data 中的具体结果
	// code=2 表示完全失败
	if okxResp.Code != "0" && okxResp.Code != "1" {
		return nil, fmt.Errorf("OKX API error: code=%s, msg=%s", okxResp.Code, okxResp.Msg)
	}

	return okxResp.Data, nil
}

// convertSymbol 将通用 symbol 转换为 OKX 格式
// 例如 BTCUSDT -> BTC-USDT-SWAP
func (t *OKXTrader) convertSymbol(symbol string) string {
	// 移除 USDT 后缀并构建 OKX 格式
	base := strings.TrimSuffix(symbol, "USDT")
	return fmt.Sprintf("%s-USDT-SWAP", base)
}

// convertSymbolBack 将 OKX 格式转回通用 symbol
// 例如 BTC-USDT-SWAP -> BTCUSDT
func (t *OKXTrader) convertSymbolBack(instId string) string {
	parts := strings.Split(instId, "-")
	if len(parts) >= 2 {
		return parts[0] + parts[1]
	}
	return instId
}

// FormatQuantity 格式化数量（将基础资产数量转换为合约张数）
func (t *OKXTrader) FormatQuantity(symbol string, quantity float64) (string, error) {
	inst, err := t.getInstrument(symbol)
	if err != nil {
		return fmt.Sprintf("%.3f", quantity), nil
	}

	// OKX 使用合约张数：数量（基础资产）/ ctVal（每张合约对应资产量）
	sz := quantity / inst.CtVal
	return t.formatSize(sz, inst), nil
}

// formatSize 将合约张数向下舍入到交易所的最小交易单位。向上舍入会
// 超过请求数量，尤其当 lotSz 为整张合约时。
func (t *OKXTrader) formatSize(sz float64, inst *OKXInstrument) string {
	if inst == nil || !(inst.LotSz > 0) || math.IsNaN(inst.LotSz) || math.IsInf(inst.LotSz, 0) || !(sz > 0) || math.IsNaN(sz) || math.IsInf(sz, 0) {
		return "0"
	}
	precision, err := tradingdomain.NewPrecisionFromStep(decimal.NewFromFloat(inst.LotSz))
	if err != nil {
		return "0"
	}
	return precision.Align(decimal.NewFromFloat(sz), tradingdomain.RoundDown).String()
}
