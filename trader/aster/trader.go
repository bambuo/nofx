package aster

import (
	"context"
	"crypto/ecdsa"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/url"
	tradingdomain "nofx/domain/trading"
	"nofx/hook"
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
			Symbol            string `json:"symbol"`
			PricePrecision    int    `json:"pricePrecision"`
			QuantityPrecision int    `json:"quantityPrecision"`
			Filters           []struct {
				FilterType string `json:"filterType"`
				TickSize   string `json:"tickSize"`
				StepSize   string `json:"stepSize"`
			} `json:"filters"`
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
			switch filter.FilterType {
			case "PRICE_FILTER":
				prec.TickSize, _ = strconv.ParseFloat(filter.TickSize, 64)
			case "LOT_SIZE":
				prec.StepSize, _ = strconv.ParseFloat(filter.StepSize, 64)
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

// sign 对请求参数签名。所有请求参数在协议层统一表示为 url.Values（字符串值）。
func (t *AsterTrader) sign(params url.Values, nonce uint64) error {
	if params == nil {
		return fmt.Errorf("missing Aster request parameters")
	}
	params.Set("recvWindow", "50000")
	params.Set("timestamp", strconv.FormatInt(time.Now().UnixMilli(), 10))
	normalized := make(map[string]string, len(params))
	for key, values := range params {
		if len(values) > 0 {
			normalized[key] = values[0]
		}
	}
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return err
	}
	jsonStr := string(encoded)

	addrUser := common.HexToAddress(t.user)
	addrSigner := common.HexToAddress(t.signer)
	nonceBig := new(big.Int).SetUint64(nonce)

	tString, _ := abi.NewType("string", "", nil)
	tAddress, _ := abi.NewType("address", "", nil)
	tUint256, _ := abi.NewType("uint256", "", nil)
	arguments := abi.Arguments{{Type: tString}, {Type: tAddress}, {Type: tAddress}, {Type: tUint256}}
	packed, err := arguments.Pack(jsonStr, addrUser, addrSigner, nonceBig)
	if err != nil {
		return fmt.Errorf("ABI encoding failed: %w", err)
	}
	hash := crypto.Keccak256(packed)
	prefixedMsg := fmt.Sprintf("\x19Ethereum Signed Message:\n%d%s", len(hash), hash)
	msgHash := crypto.Keccak256Hash([]byte(prefixedMsg))
	sig, err := crypto.Sign(msgHash.Bytes(), t.privateKey)
	if err != nil {
		return fmt.Errorf("signature failed: %w", err)
	}
	if len(sig) != 65 {
		return fmt.Errorf("signature length abnormal: %d", len(sig))
	}
	sig[64] += 27

	params.Set("user", t.user)
	params.Set("signer", t.signer)
	params.Set("signature", "0x"+hex.EncodeToString(sig))
	params.Set("nonce", strconv.FormatUint(nonce, 10))
	return nil
}

// request 发送带重试机制的 HTTP 请求。
func (t *AsterTrader) request(method, endpoint string, params url.Values) ([]byte, error) {
	return t.requestContext(context.Background(), method, endpoint, params)
}

func (t *AsterTrader) requestContext(ctx context.Context, method, endpoint string, params url.Values) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	const maxRetries = 3
	var lastErr error
	for attempt := 1; attempt <= maxRetries; attempt++ {
		nonce := t.genNonce()
		paramsCopy := make(url.Values, len(params))
		for key, values := range params {
			paramsCopy[key] = append([]string(nil), values...)
		}
		if err := t.sign(paramsCopy, nonce); err != nil {
			return nil, err
		}
		body, err := t.doRequestContext(ctx, method, endpoint, paramsCopy)
		if err == nil {
			return body, nil
		}
		lastErr = err
		if strings.Contains(err.Error(), "timeout") ||
			strings.Contains(err.Error(), "connection reset") ||
			strings.Contains(err.Error(), "EOF") {
			if attempt < maxRetries {
				timer := time.NewTimer(time.Duration(attempt) * time.Second)
				select {
				case <-ctx.Done():
					timer.Stop()
					return nil, ctx.Err()
				case <-timer.C:
				}
				continue
			}
		}
		return nil, err
	}
	return nil, fmt.Errorf("request failed (retried %d times): %w", maxRetries, lastErr)
}

func (t *AsterTrader) doRequest(method, endpoint string, params url.Values) ([]byte, error) {
	return t.doRequestContext(context.Background(), method, endpoint, params)
}

func (t *AsterTrader) doRequestContext(ctx context.Context, method, endpoint string, params url.Values) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	fullURL := t.baseURL + endpoint
	method = strings.ToUpper(method)
	values := url.Values{}
	for key, entries := range params {
		if len(entries) > 0 {
			values.Set(key, entries[0])
		}
	}
	switch method {
	case "POST":
		req, err := http.NewRequestWithContext(ctx, "POST", fullURL, strings.NewReader(values.Encode()))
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
		u, _ := url.Parse(fullURL)
		u.RawQuery = values.Encode()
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
