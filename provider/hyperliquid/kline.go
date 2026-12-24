package hyperliquid

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

const (
	MainnetAPIURL = "https://api.hyperliquid.xyz/info"
	TestnetAPIURL = "https://api.hyperliquid-testnet.xyz/info"
)

// Candle 表示 Hyperliquid 的单根 OHLCV K 线
type Candle struct {
	OpenTime   int64  `json:"t"` // 开盘时间，毫秒
	CloseTime  int64  `json:"T"` // 收盘时间，毫秒
	Symbol     string `json:"s"` // 币种 symbol
	Interval   string `json:"i"` // Interval
	Open       string `json:"o"` // 开盘价
	High       string `json:"h"` // 最高价
	Low        string `json:"l"` // 最低价
	Close      string `json:"c"` // 收盘价
	Volume     string `json:"v"` // 以基础单位计的成交量
	TradeCount int    `json:"n"` // 成交笔数
}

// CandleRequest 表示 candleSnapshot 请求
type CandleRequest struct {
	Type string            `json:"type"`
	Req  CandleRequestBody `json:"req"`
}

// CandleRequestBody 表示 candleSnapshot 请求体
type CandleRequestBody struct {
	Coin      string `json:"coin"`
	Interval  string `json:"interval"`
	StartTime int64  `json:"startTime"`
	EndTime   int64  `json:"endTime"`
}

// Client 是 Hyperliquid API 客户端
type Client struct {
	apiURL string
	client *http.Client
}

// NewClient 创建主网 Hyperliquid 客户端
func NewClient() *Client {
	return &Client{
		apiURL: MainnetAPIURL,
		client: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

// NewTestnetClient 创建测试网 Hyperliquid 客户端
func NewTestnetClient() *Client {
	return &Client{
		apiURL: TestnetAPIURL,
		client: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

// GetCandles 获取 symbol 的历史 K 线数据
// coin：symbol 名称（例如 "BTC"、"TSLA"、"AAPL"、"xyz:TSLA"）
// interval 取值："1m"、"5m"、"15m"、"1h"、"4h"、"1d"
// limit：要获取的 K 线数量（最多 5000）
func (c *Client) GetCandles(ctx context.Context, coin string, interval string, limit int) ([]Candle, error) {
	// 格式化 API 使用的币种名称（股票永续合约需要 xyz: 前缀）
	coin = FormatCoinForAPI(coin)

	// 根据 interval 和 limit 计算时间范围
	now := time.Now()
	endTime := now.UnixMilli()

	// 根据 interval 计算开始时间
	intervalDuration := getIntervalDuration(interval)
	startTime := now.Add(-intervalDuration * time.Duration(limit)).UnixMilli()

	// 构建请求
	reqBody := CandleRequest{
		Type: "candleSnapshot",
		Req: CandleRequestBody{
			Coin:      coin,
			Interval:  interval,
			StartTime: startTime,
			EndTime:   endTime,
		},
	}

	jsonBody, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal request: %w", err)
	}

	// 创建请求
	req, err := http.NewRequestWithContext(ctx, "POST", c.apiURL, bytes.NewBuffer(jsonBody))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	// 执行请求
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to execute request: %w", err)
	}
	defer resp.Body.Close()

	// 读取响应
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	// 检查状态码
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("hyperliquid API error (status %d): %s", resp.StatusCode, string(body))
	}

	// 解析响应
	var candles []Candle
	if err := json.Unmarshal(body, &candles); err != nil {
		return nil, fmt.Errorf("failed to parse response: %w (body: %s)", err, string(body))
	}

	return candles, nil
}

// GetAllMids 获取所有资产的当前中间价（默认 perp dex）
func (c *Client) GetAllMids(ctx context.Context) (map[string]string, error) {
	return c.GetAllMidsWithDex(ctx, "")
}

// GetAllMidsXYZ 获取 xyz dex（股票、外汇、商品）的当前中间价
func (c *Client) GetAllMidsXYZ(ctx context.Context) (map[string]string, error) {
	return c.GetAllMidsWithDex(ctx, XYZDex)
}

// GetAllMidsWithDex 获取指定 dex 的当前中间价
func (c *Client) GetAllMidsWithDex(ctx context.Context, dex string) (map[string]string, error) {
	reqBody := map[string]string{"type": "allMids"}
	if dex != "" {
		reqBody["dex"] = dex
	}
	jsonBody, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, "POST", c.apiURL, bytes.NewBuffer(jsonBody))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to execute request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("hyperliquid API error (status %d): %s", resp.StatusCode, string(body))
	}

	var mids map[string]string
	if err := json.Unmarshal(body, &mids); err != nil {
		return nil, fmt.Errorf("failed to parse response: %w", err)
	}

	return mids, nil
}

// GetMeta 获取所有永续资产的元数据
func (c *Client) GetMeta(ctx context.Context) (*Meta, error) {
	reqBody := map[string]string{"type": "meta"}
	jsonBody, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, "POST", c.apiURL, bytes.NewBuffer(jsonBody))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to execute request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("hyperliquid API error (status %d): %s", resp.StatusCode, string(body))
	}

	var meta Meta
	if err := json.Unmarshal(body, &meta); err != nil {
		return nil, fmt.Errorf("failed to parse response: %w", err)
	}

	return &meta, nil
}

// Meta 表示元数据响应
type Meta struct {
	Universe []AssetInfo `json:"universe"`
}

// AssetInfo 表示单个资产的信息
type AssetInfo struct {
	Name        string `json:"name"`
	SzDecimals  int    `json:"szDecimals"`
	MaxLeverage int    `json:"maxLeverage"`
}

// NormalizeCoin 为 Hyperliquid API 规范化币种名称
// Examples:
//   - "BTCUSDT" 转为 "BTC"
//   - "TSLA-USDC" 转为 "TSLA"
//   - "TESLA-USDC" 转为 "TSLA"
//   - "SAMSUNG-USDC" 转为 "SMSN"
//   - "xyz:TSLA" 转为 "TSLA"
//   - "BTC" 保持 "BTC"
func NormalizeCoin(symbol string) string {
	return NormalizeCoinBase(symbol)
}

// XYZDisplayNameToCoin 将面向用户的产品标签映射回 Hyperliquid xyz 币种名称。
// Hyperliquid 按短名称（例如 xyz:SMSN）路由 K 线与订单，而 NOFX
// 在 UI 中显示完整名称（例如 SAMSUNG-USDC）。
var XYZDisplayNameToCoin = map[string]string{
	"TESLA":             "TSLA",
	"NVIDIA":            "NVDA",
	"ROBINHOOD":         "HOOD",
	"INTEL":             "INTC",
	"PALANTIR":          "PLTR",
	"COINBASE":          "COIN",
	"APPLE":             "AAPL",
	"MICROSOFT":         "MSFT",
	"ORACLE":            "ORCL",
	"GOOGLE":            "GOOGL",
	"ALPHABET":          "GOOGL",
	"AMAZON":            "AMZN",
	"MICRON":            "MU",
	"SANDISK":           "SNDK",
	"MICROSTRATEGY":     "MSTR",
	"CIRCLE":            "CRCL",
	"NETFLIX":           "NFLX",
	"COSTCO":            "COST",
	"ELI-LILLY":         "LLY",
	"SK-HYNIX":          "SKHX",
	"SKHYNIX":           "SKHX",
	"TSMC":              "TSM",
	"RIVIAN":            "RIVN",
	"ALIBABA":           "BABA",
	"CRUDE-OIL":         "CL",
	"CRUDEOIL":          "CL",
	"NATURAL-GAS":       "NATGAS",
	"NATURALGAS":        "NATGAS",
	"SAMSUNG":           "SMSN",
	"USA-RARE-EARTH":    "USAR",
	"USARAREEARTH":      "USAR",
	"COREWEAVE":         "CRWV",
	"DOLLAR-INDEX":      "DXY",
	"DOLLARINDEX":       "DXY",
	"GAMESTOP":          "GME",
	"KOREA-200":         "KR200",
	"KOREA200":          "KR200",
	"JAPAN-225":         "JP225",
	"JAPAN225":          "JP225",
	"SOUTH-KOREA-ETF":   "EWY",
	"SOUTHKOREAETF":     "EWY",
	"JAPAN-ETF":         "EWJ",
	"JAPANETF":          "EWJ",
	"BRENT-OIL":         "BRENTOIL",
	"BRENTOIL":          "BRENTOIL",
	"HIMS-HERS":         "HIMS",
	"HIMSHERS":          "HIMS",
	"S&P-500":           "SP500",
	"SP-500":            "SP500",
	"SP500":             "SP500",
	"DRAFTKINGS":        "DKNG",
	"LITECOIN":          "LITE",
	"ENERGY-SECTOR-ETF": "XLE",
	"ENERGYSECTORETF":   "XLE",
	"TTF-GAS":           "TTF",
	"TTFGAS":            "TTF",
	"BLACKSTONE":        "BX",
	"MARVELL":           "MRVL",
	"ROCKET-LAB":        "RKLB",
	"ROCKETLAB":         "RKLB",
	"VOLATILITY":        "VOL",
	"COINBASE-PRE-IPO":  "CBRS",
	"COINBASEPREIPO":    "CBRS",
	"BRAZIL-ETF":        "EWZ",
	"BRAZILETF":         "EWZ",
	"ZOOM":              "ZM",
	"NIFTY-50":          "NIFTY",
	"NIFTY50":           "NIFTY",
	"TAIWAN-ETF":        "EWT",
	"TAIWANETF":         "EWT",
	"SPACEX-PRE-IPO":    "SPCX",
	"SPACEXPREIPO":      "SPCX",
	"IBOVESPA":          "IBOV",
}

func NormalizeXYZAlias(base string) string {
	base = strings.ToUpper(strings.TrimSpace(base))
	base = strings.TrimPrefix(base, "XYZ:")
	base = strings.TrimSuffix(base, "-USDC")
	base = strings.TrimSuffix(base, "-USD")
	if mapped, ok := XYZDisplayNameToCoin[base]; ok {
		return mapped
	}
	compact := strings.NewReplacer(" ", "", "_", "", ".", "", "/", "", "&", "AND").Replace(base)
	if mapped, ok := XYZDisplayNameToCoin[compact]; ok {
		return mapped
	}
	return base
}

// MapTimeframe 将通用时间周期字符串映射为 Hyperliquid 格式
func MapTimeframe(interval string) string {
	switch interval {
	case "1m":
		return "1m"
	case "3m":
		return "5m" // Hyperliquid 不支持 3m，改用 5m
	case "5m":
		return "5m"
	case "15m":
		return "15m"
	case "30m":
		return "30m"
	case "1h":
		return "1h"
	case "2h":
		return "1h" // Hyperliquid 不支持 2h，改用 1h
	case "4h":
		return "4h"
	case "6h":
		return "4h" // Hyperliquid 不支持 6h，改用 4h
	case "8h":
		return "8h"
	case "12h":
		return "12h"
	case "1d":
		return "1d"
	case "3d":
		return "1d" // Hyperliquid 不支持 3d，改用 1d
	case "1w":
		return "1w"
	case "1M":
		return "1M"
	default:
		return "5m" // 默认使用 5 分钟
	}
}

// getIntervalDuration 返回给定 interval 的时长
func getIntervalDuration(interval string) time.Duration {
	switch interval {
	case "1m":
		return time.Minute
	case "5m":
		return 5 * time.Minute
	case "15m":
		return 15 * time.Minute
	case "30m":
		return 30 * time.Minute
	case "1h":
		return time.Hour
	case "4h":
		return 4 * time.Hour
	case "8h":
		return 8 * time.Hour
	case "12h":
		return 12 * time.Hour
	case "1d":
		return 24 * time.Hour
	case "1w":
		return 7 * 24 * time.Hour
	case "1M":
		return 30 * 24 * time.Hour
	default:
		return 5 * time.Minute
	}
}

// 用于股票永续合约、外汇和商品的 XYZ Dex 名称
const XYZDex = "xyz"

// Hyperliquid xyz dex 上可用的股票永续合约 symbol
// 调用 API 时使用 xyz:SYMBOL 格式
var StockPerpsSymbols = []string{
	"TSLA",  // Tesla
	"AAPL",  // Apple
	"NVDA",  // Nvidia
	"MSFT",  // Microsoft
	"META",  // Meta
	"AMZN",  // Amazon
	"GOOGL", // Alphabet
	"AMD",   // AMD
	"COIN",  // Coinbase
	"NFLX",  // Netflix
	"PLTR",  // Palantir
	"HOOD",  // Robinhood
	"INTC",  // Intel
	"MSTR",  // MicroStrategy
	"TSM",   // TSMC
	"ORCL",  // Oracle
	"MU",    // Micron
	"RIVN",  // Rivian
	"COST",  // Costco
	"LLY",   // 礼来（Eli Lilly）
	"CRCL",  // Circle（新增）
	"SKHX",  // Skyward（新增）
	"SNDK",  // SanDisk（新增）
}

// xyz dex 上的外汇和商品
var XYZOtherSymbols = []string{
	"GOLD",   // Gold
	"SILVER", // Silver
	"EUR",    // EUR/USD
	"JPY",    // USD/JPY
	"XYZ100", // Index
}

// IsStockPerp 检查 symbol 是否为股票永续合约
func IsStockPerp(symbol string) bool {
	coin := NormalizeCoinBase(symbol)
	return slices.Contains(StockPerpsSymbols, coin)
}

// IsXYZAsset 检查 symbol 是否位于 xyz dex（股票、外汇、商品）。
//
// 检测优先依据后缀，其次依据硬编码列表：
//  1. `xyz:` 前缀或 `-USDC` 后缀是明确的 Hyperliquid 信号 ——
//     这些标记只来源于 Hyperliquid USDC 列表。
//     这让新上市的股票永续合约（QNT、ARM 等）无需在每次
//     Hyperliquid 新增代码时修改程序。
//  2. 不含限定后缀的基础符号（例如 "QNT"）仍回退到
//     硬编码的 StockPerpsSymbols / XYZOtherSymbols / 显示别名列表，
//     使传入预先规范化基础 symbol 的调用方继续正常工作。
func IsXYZAsset(symbol string) bool {
	trimmed := strings.ToUpper(strings.TrimSpace(symbol))
	if strings.HasPrefix(strings.ToLower(trimmed), "xyz:") || strings.HasSuffix(trimmed, "-USDC") {
		return true
	}
	coin := NormalizeCoinBase(symbol)
	// 检查股票永续合约
	if slices.Contains(StockPerpsSymbols, coin) {
		return true
	}
	// 检查其他 xyz 资产
	if slices.Contains(XYZOtherSymbols, coin) {
		return true
	}
	// 检查 NOFX 中以完整显示名别名表示的新 xyz 资产。
	for _, s := range XYZDisplayNameToCoin {
		if s == coin {
			return true
		}
	}
	return false
}

// NormalizeCoinBase 移除常见后缀以获取基础 symbol
func NormalizeCoinBase(symbol string) string {
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	hasXYZPrefix := strings.HasPrefix(symbol, "XYZ:")
	// 如存在则移除 xyz: 前缀
	if hasXYZPrefix {
		return NormalizeXYZAlias(strings.TrimPrefix(symbol, "XYZ:"))
	}
	// 移除 -USDC 后缀
	if before, ok := strings.CutSuffix(symbol, "-USDC"); ok {
		return NormalizeXYZAlias(before)
	}
	// 移除 USDT 后缀
	if before, ok := strings.CutSuffix(symbol, "USDT"); ok {
		return before
	}
	// 移除 USD 后缀
	if before, ok := strings.CutSuffix(symbol, "USD"); ok {
		return before
	}
	return NormalizeXYZAlias(symbol)
}

// FormatCoinForAPI 为 Hyperliquid API 格式化币种名称。
// 股票永续合约需要 xyz:SYMBOL 格式，加密货币使用普通 symbol。
//
// 判断顺序：
//  1. 原始输入带 `xyz:` 前缀或 `-USDC` 后缀 ⇒ xyz 资产
//     （这些标记为 Hyperliquid 特有，因此无论基础 symbol 是否出现在
//     硬编码列表中，结论都明确无疑）。
//  2. 去除后缀后，如果基础符号匹配已知 xyz 资产
//     （股票永续合约、外汇、商品、显示别名）⇒ 也属于 xyz。
//  3. 否则视为加密货币。
func FormatCoinForAPI(symbol string) string {
	trimmed := strings.TrimSpace(symbol)
	upper := strings.ToUpper(trimmed)
	hasExplicitXYZ := strings.HasPrefix(strings.ToLower(trimmed), "xyz:")
	hasUSDCSuffix := strings.HasSuffix(upper, "-USDC")
	base := NormalizeCoinBase(symbol)
	if hasExplicitXYZ || hasUSDCSuffix || IsXYZAsset(base) {
		return "xyz:" + base
	}
	return base
}
