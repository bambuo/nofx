package alpaca

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"nofx/config"
	"time"
)

const (
	DataAPIURL = "https://data.alpaca.markets/v2"
)

// Bar 表示 Alpaca 的单根 OHLCV K 线
type Bar struct {
	Timestamp  time.Time `json:"t"`
	Open       float64   `json:"o"`
	High       float64   `json:"h"`
	Low        float64   `json:"l"`
	Close      float64   `json:"c"`
	Volume     uint64    `json:"v"`
	TradeCount uint64    `json:"n"`
	VWAP       float64   `json:"vw"`
}

// BarsResponse 表示 Alpaca bars API 的响应
type BarsResponse struct {
	Bars          []Bar  `json:"bars"`
	Symbol        string `json:"symbol"`
	NextPageToken string `json:"next_page_token"`
}

// Client 是 Alpaca API 客户端
type Client struct {
	apiKey    string
	secretKey string
	client    *http.Client
}

// NewClient 根据配置创建 Alpaca 客户端
func NewClient() *Client {
	cfg := config.Get()
	return &Client{
		apiKey:    cfg.AlpacaAPIKey,
		secretKey: cfg.AlpacaSecretKey,
		client: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

// NewClientWithKeys 使用提供的密钥创建 Alpaca 客户端
func NewClientWithKeys(apiKey, secretKey string) *Client {
	return &Client{
		apiKey:    apiKey,
		secretKey: secretKey,
		client: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

// GetBars 获取 symbol 的历史 K 线
// timeframe 取值：1Min、5Min、15Min、30Min、1Hour、4Hour、1Day、1Week、1Month
func (c *Client) GetBars(ctx context.Context, symbol string, timeframe string, limit int) ([]Bar, error) {
	if c.apiKey == "" || c.secretKey == "" {
		return nil, fmt.Errorf("alpaca API keys not configured")
	}

	// 构建 URL
	endpoint := fmt.Sprintf("%s/stocks/%s/bars", DataAPIURL, symbol)
	params := url.Values{}
	params.Set("timeframe", timeframe)
	params.Set("limit", fmt.Sprintf("%d", limit))
	params.Set("adjustment", "raw")
	params.Set("feed", "iex") // 使用 IEX 数据源（免费层）

	// 设置时间范围：日内取最近 30 天，日线取最近 2 年
	now := time.Now()
	var start time.Time
	switch timeframe {
	case "1Day", "1Week", "1Month":
		start = now.AddDate(-2, 0, 0) // 回溯 2 年
	default:
		start = now.AddDate(0, 0, -30) // 日内回溯 30 天
	}
	params.Set("start", start.Format(time.RFC3339))
	params.Set("end", now.Format(time.RFC3339))

	fullURL := endpoint + "?" + params.Encode()

	// 创建请求
	req, err := http.NewRequestWithContext(ctx, "GET", fullURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	// 设置认证请求头
	req.Header.Set("APCA-API-KEY-ID", c.apiKey)
	req.Header.Set("APCA-API-SECRET-KEY", c.secretKey)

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
		return nil, fmt.Errorf("alpaca API error (status %d): %s", resp.StatusCode, string(body))
	}

	// 解析响应
	var result BarsResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("failed to parse response: %w", err)
	}

	return result.Bars, nil
}

// MapTimeframe 将通用时间周期字符串映射为 Alpaca 格式
func MapTimeframe(interval string) string {
	switch interval {
	case "1m":
		return "1Min"
	case "3m":
		return "1Min" // Alpaca 不支持 3m，改用 1m
	case "5m":
		return "5Min"
	case "10m":
		return "15Min" // Alpaca 不支持 10m，改用 15m
	case "15m":
		return "15Min"
	case "30m":
		return "30Min"
	case "1h":
		return "1Hour"
	case "2h":
		return "1Hour" // Alpaca 不支持 2h，改用 1h
	case "4h":
		return "4Hour"
	case "6h":
		return "4Hour" // Alpaca 不支持 6h，改用 4h
	case "8h":
		return "4Hour" // Alpaca 不支持 8h，改用 4h
	case "12h":
		return "4Hour" // Alpaca 不支持 12h，改用 4h
	case "1d":
		return "1Day"
	case "3d":
		return "1Day" // Alpaca 不支持 3d，改用 1d
	case "1w":
		return "1Week"
	case "1M":
		return "1Month"
	default:
		return "5Min" // 默认使用 5 分钟
	}
}
