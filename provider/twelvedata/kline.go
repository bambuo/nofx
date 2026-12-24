package twelvedata

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"nofx/config"
	"strconv"
	"time"
)

const (
	BaseURL = "https://api.twelvedata.com"
)

// Bar 表示 Twelve Data 的单根 OHLCV K 线
type Bar struct {
	Datetime string `json:"datetime"`
	Open     string `json:"open"`
	High     string `json:"high"`
	Low      string `json:"low"`
	Close    string `json:"close"`
	Volume   string `json:"volume,omitempty"`
}

// TimeSeriesResponse 表示 Twelve Data time_series API 的响应
type TimeSeriesResponse struct {
	Meta    Meta   `json:"meta"`
	Values  []Bar  `json:"values"`
	Status  string `json:"status"`
	Code    int    `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

// Meta 包含时间序列的元数据
type Meta struct {
	Symbol           string `json:"symbol"`
	Interval         string `json:"interval"`
	CurrencyBase     string `json:"currency_base,omitempty"`
	CurrencyQuote    string `json:"currency_quote,omitempty"`
	Type             string `json:"type,omitempty"`
	Exchange         string `json:"exchange,omitempty"`
	ExchangeTimezone string `json:"exchange_timezone,omitempty"`
}

// QuoteResponse 表示 Twelve Data quote API 的响应
type QuoteResponse struct {
	Symbol           string `json:"symbol"`
	Name             string `json:"name"`
	Exchange         string `json:"exchange"`
	Open             string `json:"open"`
	High             string `json:"high"`
	Low              string `json:"low"`
	Close            string `json:"close"`
	PreviousClose    string `json:"previous_close"`
	Volume           string `json:"volume,omitempty"`
	Change           string `json:"change"`
	PercentChange    string `json:"percent_change"`
	AverageVolume    string `json:"average_volume,omitempty"`
	FiftyTwoWeekHigh string `json:"fifty_two_week_high,omitempty"`
	FiftyTwoWeekLow  string `json:"fifty_two_week_low,omitempty"`
	Datetime         string `json:"datetime"`
	Status           string `json:"status,omitempty"`
	Code             int    `json:"code,omitempty"`
	Message          string `json:"message,omitempty"`
}

// Client 是 Twelve Data API 客户端
type Client struct {
	apiKey string
	client *http.Client
}

// NewClient 根据配置创建 Twelve Data 客户端
func NewClient() *Client {
	return &Client{
		apiKey: config.Get().TwelveDataKey,
		client: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

// NewClientWithKey 使用提供的密钥创建 Twelve Data 客户端
func NewClientWithKey(apiKey string) *Client {
	return &Client{
		apiKey: apiKey,
		client: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

// GetTimeSeries 获取 symbol 的历史 K 线
// interval 取值：1min、5min、15min、30min、45min、1h、2h、4h、1day、1week、1month
func (c *Client) GetTimeSeries(ctx context.Context, symbol string, interval string, limit int) (*TimeSeriesResponse, error) {
	if c.apiKey == "" {
		return nil, fmt.Errorf("twelve data API key not configured")
	}

	// 构建 URL
	endpoint := fmt.Sprintf("%s/time_series", BaseURL)
	params := url.Values{}
	params.Set("symbol", symbol)
	params.Set("interval", interval)
	params.Set("outputsize", fmt.Sprintf("%d", limit))
	params.Set("apikey", c.apiKey)

	fullURL := endpoint + "?" + params.Encode()

	// 创建请求
	req, err := http.NewRequestWithContext(ctx, "GET", fullURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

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

	// 解析响应
	var result TimeSeriesResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("failed to parse response: %w", err)
	}

	// 检查 API 错误
	if result.Status == "error" {
		return nil, fmt.Errorf("twelve data API error: %s", result.Message)
	}

	return &result, nil
}

// GetQuote 获取 symbol 的实时报价
func (c *Client) GetQuote(ctx context.Context, symbol string) (*QuoteResponse, error) {
	if c.apiKey == "" {
		return nil, fmt.Errorf("twelve data API key not configured")
	}

	// 构建 URL
	endpoint := fmt.Sprintf("%s/quote", BaseURL)
	params := url.Values{}
	params.Set("symbol", symbol)
	params.Set("apikey", c.apiKey)

	fullURL := endpoint + "?" + params.Encode()

	// 创建请求
	req, err := http.NewRequestWithContext(ctx, "GET", fullURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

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

	// 解析响应
	var result QuoteResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("failed to parse response: %w", err)
	}

	// 检查 API 错误
	if result.Status == "error" {
		return nil, fmt.Errorf("twelve data API error: %s", result.Message)
	}

	return &result, nil
}

// MapTimeframe 将通用时间周期字符串映射为 Twelve Data 格式
func MapTimeframe(interval string) string {
	switch interval {
	case "1m":
		return "1min"
	case "3m":
		return "5min" // Twelve Data 不支持 3m，改用 5m
	case "5m":
		return "5min"
	case "10m":
		return "15min" // Twelve Data 不支持 10m，改用 15m
	case "15m":
		return "15min"
	case "30m":
		return "30min"
	case "1h":
		return "1h"
	case "2h":
		return "2h"
	case "4h":
		return "4h"
	case "6h":
		return "4h" // Twelve Data 不支持 6h，改用 4h
	case "8h":
		return "4h" // Twelve Data 不支持 8h，改用 4h
	case "12h":
		return "4h" // Twelve Data 不支持 12h，改用 4h
	case "1d":
		return "1day"
	case "3d":
		return "1day" // Twelve Data 不支持 3d，改用 1d
	case "1w":
		return "1week"
	case "1M":
		return "1month"
	default:
		return "5min" // 默认使用 5 分钟
	}
}

// ParseBar 将 Twelve Data K 线转换为数值
func ParseBar(bar Bar) (open, high, low, close, volume float64, timestamp int64, err error) {
	open, err = strconv.ParseFloat(bar.Open, 64)
	if err != nil {
		return 0, 0, 0, 0, 0, 0, fmt.Errorf("failed to parse open: %w", err)
	}
	high, err = strconv.ParseFloat(bar.High, 64)
	if err != nil {
		return 0, 0, 0, 0, 0, 0, fmt.Errorf("failed to parse high: %w", err)
	}
	low, err = strconv.ParseFloat(bar.Low, 64)
	if err != nil {
		return 0, 0, 0, 0, 0, 0, fmt.Errorf("failed to parse low: %w", err)
	}
	close, err = strconv.ParseFloat(bar.Close, 64)
	if err != nil {
		return 0, 0, 0, 0, 0, 0, fmt.Errorf("failed to parse close: %w", err)
	}

	// 外汇的成交量可能为空
	if bar.Volume != "" {
		volume, _ = strconv.ParseFloat(bar.Volume, 64)
	}

	// 解析日期时间 —— 格式为 "2024-01-15 09:30:00" 或 "2024-01-15"
	var t time.Time
	if len(bar.Datetime) > 10 {
		t, err = time.Parse("2006-01-02 15:04:05", bar.Datetime)
	} else {
		t, err = time.Parse("2006-01-02", bar.Datetime)
	}
	if err != nil {
		return 0, 0, 0, 0, 0, 0, fmt.Errorf("failed to parse datetime: %w", err)
	}
	timestamp = t.UnixMilli()

	return open, high, low, close, volume, timestamp, nil
}
