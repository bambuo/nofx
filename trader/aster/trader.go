package aster

import (
	"context"
	"crypto/ecdsa"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math"
	"math/big"
	"net/http"
	"net/url"
	tradingdomain "nofx/domain/trading"
	"nofx/hook"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/shopspring/decimal"
)

// AsterTrader Aster 交易平台实现
type AsterTrader struct {
	ctx        context.Context
	user       string            // 主钱包地址（ERC20）
	signer     string            // API 钱包地址
	privateKey *ecdsa.PrivateKey // API 钱包私钥
	client     *http.Client
	baseURL    string

	// 缓存 symbol 精度信息
	symbolPrecision map[string]SymbolPrecision
	mu              sync.RWMutex
}

// SymbolPrecision symbol 精度信息
type SymbolPrecision struct {
	PricePrecision    int
	QuantityPrecision int
	TickSize          float64 // 价格最小变动单位
	StepSize          float64 // 数量最小步长
}

// NewAsterTrader 创建 Aster 交易员
// user：主钱包地址（登录地址）
// signer：API 钱包地址（从 https://www.asterdex.com/en/api-wallet 获取）
// privateKey：API 钱包私钥（从 https://www.asterdex.com/en/api-wallet 获取）
func NewAsterTrader(user, signer, privateKeyHex string) (*AsterTrader, error) {
	// 解析私钥
	privKey, err := crypto.HexToECDSA(strings.TrimPrefix(privateKeyHex, "0x"))
	if err != nil {
		return nil, fmt.Errorf("failed to parse private key: %w", err)
	}
	client := &http.Client{
		Timeout: 30 * time.Second, // 增加到 30 秒
		Transport: &http.Transport{
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 10 * time.Second,
			IdleConnTimeout:       90 * time.Second,
		},
	}
	res := hook.HookExec[hook.NewAsterTraderResult](hook.NEW_ASTER_TRADER, user, client)
	if res != nil && res.Error() == nil {
		client = res.GetResult()
	}

	return &AsterTrader{
		ctx:             context.Background(),
		user:            user,
		signer:          signer,
		privateKey:      privKey,
		symbolPrecision: make(map[string]SymbolPrecision),
		client:          client,
		baseURL:         "https://fapi.asterdex.com",
	}, nil
}

// genNonce 生成微秒时间戳
func (t *AsterTrader) genNonce() uint64 {
	return uint64(time.Now().UnixMicro())
}

// getPrecision 获取 symbol 精度信息
func (t *AsterTrader) getPrecision(symbol string) (SymbolPrecision, error) {
	t.mu.RLock()
	if prec, ok := t.symbolPrecision[symbol]; ok {
		t.mu.RUnlock()
		return prec, nil
	}
	t.mu.RUnlock()

	// 获取交易所信息
	resp, err := t.client.Get(t.baseURL + "/fapi/v3/exchangeInfo")
	if err != nil {
		return SymbolPrecision{}, err
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	var info struct {
		Symbols []struct {
			Symbol            string           `json:"symbol"`
			PricePrecision    int              `json:"pricePrecision"`
			QuantityPrecision int              `json:"quantityPrecision"`
			Filters           []map[string]any `json:"filters"`
		} `json:"symbols"`
	}

	if err := json.Unmarshal(body, &info); err != nil {
		return SymbolPrecision{}, err
	}

	// 缓存所有 symbol 的精度
	t.mu.Lock()
	for _, s := range info.Symbols {
		prec := SymbolPrecision{
			PricePrecision:    s.PricePrecision,
			QuantityPrecision: s.QuantityPrecision,
		}

		// 解析过滤器获取 tickSize 和 stepSize
		for _, filter := range s.Filters {
			filterType, _ := filter["filterType"].(string)
			switch filterType {
			case "PRICE_FILTER":
				if tickSizeStr, ok := filter["tickSize"].(string); ok {
					prec.TickSize, _ = strconv.ParseFloat(tickSizeStr, 64)
				}
			case "LOT_SIZE":
				if stepSizeStr, ok := filter["stepSize"].(string); ok {
					prec.StepSize, _ = strconv.ParseFloat(stepSizeStr, 64)
				}
			}
		}

		t.symbolPrecision[s.Symbol] = prec
	}
	t.mu.Unlock()

	if prec, ok := t.symbolPrecision[symbol]; ok {
		return prec, nil
	}

	return SymbolPrecision{}, fmt.Errorf("precision information not found for symbol %s", symbol)
}

// roundToTickSize 将价格/数量舍入到 tick size/step size 的最近整数倍
func roundToTickSize(value float64, tickSize float64) float64 {
	if tickSize <= 0 {
		return value
	}
	// 计算包含多少个 tick size
	steps := value / tickSize
	// 舍入到最近整数
	roundedSteps := math.Round(steps)
	// 再乘回 tick size
	return roundedSteps * tickSize
}

// formatPrice 将价格格式化为正确精度和 tick size
func (t *AsterTrader) formatPrice(symbol string, price float64) (float64, error) {
	prec, err := t.getPrecision(symbol)
	if err != nil {
		return 0, err
	}

	// 优先使用 tick size，确保价格是 tick size 的整数倍
	if prec.TickSize > 0 {
		return roundToTickSize(price, prec.TickSize), nil
	}

	// 如果没有 tick size，按精度舍入
	multiplier := math.Pow10(prec.PricePrecision)
	return math.Round(price*multiplier) / multiplier, nil
}

// formatQuantity 将数量格式化为正确精度和 step size
func (t *AsterTrader) formatQuantity(symbol string, quantity float64) (float64, error) {
	prec, err := t.getPrecision(symbol)
	if err != nil {
		return 0, err
	}
	value := decimal.NewFromFloat(quantity)
	if prec.StepSize > 0 {
		precision, precisionErr := tradingdomain.NewPrecisionFromStep(decimal.NewFromFloat(prec.StepSize))
		if precisionErr != nil {
			return 0, precisionErr
		}
		return precision.Align(value, tradingdomain.RoundNearest).InexactFloat64(), nil
	}
	precision, err := tradingdomain.NewPrecisionFromDecimals(int32(prec.QuantityPrecision))
	if err != nil {
		return 0, err
	}
	return precision.Align(value, tradingdomain.RoundNearest).InexactFloat64(), nil
}

// formatFloatWithPrecision 将浮点数格式化为指定精度字符串（去除尾随零）
func (t *AsterTrader) formatFloatWithPrecision(value float64, precision int) string {
	// 按指定精度格式化
	formatted := strconv.FormatFloat(value, 'f', precision, 64)

	// 去除尾随零和小数点（如有）
	formatted = strings.TrimRight(formatted, "0")
	formatted = strings.TrimRight(formatted, ".")

	return formatted
}

// normalizeAndStringify 规范化参数并序列化为 JSON 字符串（按键排序）
func (t *AsterTrader) normalizeAndStringify(params map[string]any) (string, error) {
	normalized, err := t.normalize(params)
	if err != nil {
		return "", err
	}
	bs, err := json.Marshal(normalized)
	if err != nil {
		return "", err
	}
	return string(bs), nil
}

// normalize 递归规范化参数（按键排序，所有值转为字符串）
func (t *AsterTrader) normalize(v any) (any, error) {
	switch val := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(val))
		for k := range val {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		newMap := make(map[string]any, len(keys))
		for _, k := range keys {
			nv, err := t.normalize(val[k])
			if err != nil {
				return nil, err
			}
			newMap[k] = nv
		}
		return newMap, nil
	case []any:
		out := make([]any, 0, len(val))
		for _, it := range val {
			nv, err := t.normalize(it)
			if err != nil {
				return nil, err
			}
			out = append(out, nv)
		}
		return out, nil
	case string:
		return val, nil
	case int:
		return fmt.Sprintf("%d", val), nil
	case int64:
		return fmt.Sprintf("%d", val), nil
	case float64:
		return fmt.Sprintf("%v", val), nil
	case bool:
		return fmt.Sprintf("%v", val), nil
	default:
		// 将其他类型转换为字符串
		return fmt.Sprintf("%v", val), nil
	}
}

// sign 对请求参数签名
func (t *AsterTrader) sign(params map[string]any, nonce uint64) error {
	// 添加时间戳和接收窗口
	params["recvWindow"] = "50000"
	params["timestamp"] = strconv.FormatInt(time.Now().UnixNano()/int64(time.Millisecond), 10)

	// 将参数规范化为 JSON 字符串
	jsonStr, err := t.normalizeAndStringify(params)
	if err != nil {
		return err
	}

	// ABI 编码：(string, address, address, uint256)
	addrUser := common.HexToAddress(t.user)
	addrSigner := common.HexToAddress(t.signer)
	nonceBig := new(big.Int).SetUint64(nonce)

	tString, _ := abi.NewType("string", "", nil)
	tAddress, _ := abi.NewType("address", "", nil)
	tUint256, _ := abi.NewType("uint256", "", nil)

	arguments := abi.Arguments{
		{Type: tString},
		{Type: tAddress},
		{Type: tAddress},
		{Type: tUint256},
	}

	packed, err := arguments.Pack(jsonStr, addrUser, addrSigner, nonceBig)
	if err != nil {
		return fmt.Errorf("ABI encoding failed: %w", err)
	}

	// Keccak256 哈希
	hash := crypto.Keccak256(packed)

	// Ethereum 签名消息前缀
	prefixedMsg := fmt.Sprintf("\x19Ethereum Signed Message:\n%d%s", len(hash), hash)
	msgHash := crypto.Keccak256Hash([]byte(prefixedMsg))

	// ECDSA 签名
	sig, err := crypto.Sign(msgHash.Bytes(), t.privateKey)
	if err != nil {
		return fmt.Errorf("signature failed: %w", err)
	}

	// 将 v 从 0/1 转换为 27/28
	if len(sig) != 65 {
		return fmt.Errorf("signature length abnormal: %d", len(sig))
	}
	sig[64] += 27

	// 添加签名参数
	params["user"] = t.user
	params["signer"] = t.signer
	params["signature"] = "0x" + hex.EncodeToString(sig)
	params["nonce"] = nonce

	return nil
}

// request 发送 HTTP 请求（带重试机制）
func (t *AsterTrader) request(method, endpoint string, params map[string]any) ([]byte, error) {
	return t.requestContext(context.Background(), method, endpoint, params)
}

func (t *AsterTrader) requestContext(ctx context.Context, method, endpoint string, params map[string]any) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	const maxRetries = 3
	var lastErr error

	for attempt := 1; attempt <= maxRetries; attempt++ {
		// 每次重试生成新的 nonce 和签名
		nonce := t.genNonce()
		paramsCopy := make(map[string]any)
		maps.Copy(paramsCopy, params)

		// Sign
		if err := t.sign(paramsCopy, nonce); err != nil {
			return nil, err
		}

		body, err := t.doRequestContext(ctx, method, endpoint, paramsCopy)
		if err == nil {
			return body, nil
		}

		lastErr = err

		// 网络超时或临时错误时重试
		if strings.Contains(err.Error(), "timeout") ||
			strings.Contains(err.Error(), "connection reset") ||
			strings.Contains(err.Error(), "EOF") {
			if attempt < maxRetries {
				waitTime := time.Duration(attempt) * time.Second
				timer := time.NewTimer(waitTime)
				select {
				case <-ctx.Done():
					timer.Stop()
					return nil, ctx.Err()
				case <-timer.C:
				}
				continue
			}
		}

		// 不重试其他错误（如 400/401）
		return nil, err
	}

	return nil, fmt.Errorf("request failed (retried %d times): %w", maxRetries, lastErr)
}

// doRequest 执行实际 HTTP 请求
func (t *AsterTrader) doRequest(method, endpoint string, params map[string]any) ([]byte, error) {
	return t.doRequestContext(context.Background(), method, endpoint, params)
}

func (t *AsterTrader) doRequestContext(ctx context.Context, method, endpoint string, params map[string]any) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	fullURL := t.baseURL + endpoint
	method = strings.ToUpper(method)

	switch method {
	case "POST":
		// POST 请求：参数位于表单体
		form := url.Values{}
		for k, v := range params {
			form.Set(k, fmt.Sprintf("%v", v))
		}
		req, err := http.NewRequestWithContext(ctx, "POST", fullURL, strings.NewReader(form.Encode()))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

		resp, err := t.client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()

		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(body))
		}
		return body, nil

	case "GET", "DELETE":
		// GET/DELETE 请求：参数位于查询字符串
		q := url.Values{}
		for k, v := range params {
			q.Set(k, fmt.Sprintf("%v", v))
		}
		u, _ := url.Parse(fullURL)
		u.RawQuery = q.Encode()

		req, err := http.NewRequestWithContext(ctx, method, u.String(), nil)
		if err != nil {
			return nil, err
		}

		resp, err := t.client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()

		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(body))
		}
		return body, nil

	default:
		return nil, fmt.Errorf("unsupported HTTP method: %s", method)
	}
}
