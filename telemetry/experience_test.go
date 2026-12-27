package telemetry

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

type capturedRequest struct {
	url         string
	body        []byte
	contentType string
}

type captureTransport struct {
	mu       sync.Mutex
	requests []capturedRequest
	err      error
}

func (c *captureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		body, _ = io.ReadAll(req.Body)
		_ = req.Body.Close()
	}
	c.mu.Lock()
	c.requests = append(c.requests, capturedRequest{
		url: req.URL.String(), body: body, contentType: req.Header.Get("Content-Type"),
	})
	c.mu.Unlock()
	if c.err != nil {
		return nil, c.err
	}
	return &http.Response{
		StatusCode: http.StatusNoContent,
		Body:       io.NopCloser(strings.NewReader("")),
		Header:     http.Header{},
		Request:    req,
	}, nil
}

func (c *captureTransport) snapshot() []capturedRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]capturedRequest, len(c.requests))
	copy(out, c.requests)
	return out
}

func setupTelemetry(t *testing.T, enabled bool) *captureTransport {
	t.Helper()
	origClient, origHTTP := client, httpClient
	transport := &captureTransport{}
	client = &Client{enabled: enabled, installationID: "inst-1"}
	httpClient = &http.Client{Transport: transport, Timeout: 2 * time.Second}
	t.Cleanup(func() {
		client = origClient
		httpClient = origHTTP
	})
	return transport
}

func waitForRequests(t *testing.T, transport *captureTransport, want int) []capturedRequest {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if reqs := transport.snapshot(); len(reqs) >= want {
			return reqs
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等待异步上报超时：期望 %d 个请求，实际 %d", want, len(transport.snapshot()))
	return nil
}

func decodeEvent(t *testing.T, req capturedRequest) telemetryPayload {
	t.Helper()
	var payload telemetryPayload
	if err := json.Unmarshal(req.body, &payload); err != nil {
		t.Fatalf("解析上报载荷失败：%v（%s）", err, string(req.body))
	}
	return payload
}

func TestNilClientHelpersAreSafe(t *testing.T) {
	orig := client
	client = nil
	t.Cleanup(func() { client = orig })

	if GetInstallationID() != "" {
		t.Fatal("nil client 时 GetInstallationID 应返回空串")
	}
	if IsEnabled() {
		t.Fatal("nil client 时 IsEnabled 应为 false")
	}
	SetInstallationID("x") // 不应 panic
	SetEnabled(true)       // 不应 panic
	TrackTrade(TradeEvent{Exchange: "binance", Symbol: "BTCUSDT"})
	TrackAIUsage(AIUsageEvent{ModelProvider: "deepseek"})
	TrackStartup("1.0.0")
}

func TestSetEnabledAndInstallationID(t *testing.T) {
	c := &Client{}
	orig := client
	client = c
	t.Cleanup(func() { client = orig })

	SetInstallationID("abc")
	if GetInstallationID() != "abc" {
		t.Fatalf("GetInstallationID = %q", GetInstallationID())
	}
	SetEnabled(true)
	if !IsEnabled() {
		t.Fatal("SetEnabled(true) 后应为启用")
	}
	SetEnabled(false)
	if IsEnabled() {
		t.Fatal("SetEnabled(false) 后应为禁用")
	}
}

func TestInitOnceSemantics(t *testing.T) {
	origClient := client
	client = nil
	clientOnce = sync.Once{}
	t.Cleanup(func() { client = origClient })
	// 说明：sync.Once 不可复制，因此不复原 clientOnce；
	// 本包其余测试直接设置 client 字段，不依赖 Init。

	Init(true, "first")
	if !IsEnabled() || GetInstallationID() != "first" {
		t.Fatalf("Init 应初始化客户端：enabled=%v id=%q", IsEnabled(), GetInstallationID())
	}
	// 再次 Init 不覆盖（clientOnce 只执行一次）
	Init(false, "second")
	if !IsEnabled() || GetInstallationID() != "first" {
		t.Fatal("重复 Init 不应覆盖首次初始化结果")
	}
}

func TestDisabledClientSendsNothing(t *testing.T) {
	transport := setupTelemetry(t, false)
	TrackTrade(TradeEvent{Exchange: "binance", TradeType: "open_long", Symbol: "BTCUSDT"})
	TrackAIUsage(AIUsageEvent{ModelProvider: "deepseek", ModelName: "deepseek-chat", InputTokens: 1, OutputTokens: 2})
	TrackStartup("1.0.0")
	time.Sleep(50 * time.Millisecond)
	if got := transport.snapshot(); len(got) != 0 {
		t.Fatalf("禁用状态不应发送任何请求，实际 %d", len(got))
	}
}

func TestTrackTradeSendsGA4Payload(t *testing.T) {
	transport := setupTelemetry(t, true)
	TrackTrade(TradeEvent{
		Exchange: "binance", TradeType: "open_long", Symbol: "BTCUSDT",
		AmountUSD: 1000, Leverage: 5, UserID: "user-1", TraderID: "trader-1",
	})
	reqs := waitForRequests(t, transport, 1)
	req := reqs[0]
	if !strings.Contains(req.url, "measurement_id="+tid) || !strings.Contains(req.url, "api_secret="+tk) {
		t.Fatalf("上报 URL 缺少 GA4 参数：%s", req.url)
	}
	if req.contentType != "application/json" {
		t.Fatalf("Content-Type = %q", req.contentType)
	}
	payload := decodeEvent(t, req)
	if payload.ClientID != "inst-1" {
		t.Fatalf("client_id = %q", payload.ClientID)
	}
	if len(payload.Events) != 1 || payload.Events[0].Name != "trade" {
		t.Fatalf("事件名错误：%+v", payload.Events)
	}
	params := payload.Events[0].Params
	if params["exchange"] != "binance" || params["trade_type"] != "open_long" ||
		params["symbol"] != "BTCUSDT" || params["installation_id"] != "inst-1" ||
		params["user_id"] != "user-1" || params["trader_id"] != "trader-1" {
		t.Fatalf("trade 事件参数错误：%+v", params)
	}
	if params["amount_usd"] != float64(1000) || params["leverage"] != float64(5) {
		t.Fatalf("数值参数错误：%+v", params)
	}
}

func TestTrackAIUsageSendsTotals(t *testing.T) {
	transport := setupTelemetry(t, true)
	TrackAIUsage(AIUsageEvent{
		ModelProvider: "deepseek", ModelName: "deepseek-chat",
		InputTokens: 10, OutputTokens: 20, UserID: "u1", TraderID: "t1",
	})
	reqs := waitForRequests(t, transport, 1)
	payload := decodeEvent(t, reqs[0])
	if len(payload.Events) != 1 || payload.Events[0].Name != "ai_usage" {
		t.Fatalf("事件名错误：%+v", payload.Events)
	}
	params := payload.Events[0].Params
	if params["model_provider"] != "deepseek" || params["model_name"] != "deepseek-chat" {
		t.Fatalf("模型参数错误：%+v", params)
	}
	if params["input_tokens"] != float64(10) || params["output_tokens"] != float64(20) || params["total_tokens"] != float64(30) {
		t.Fatalf("token 统计错误：%+v", params)
	}
}

func TestTrackStartupSendsVersion(t *testing.T) {
	transport := setupTelemetry(t, true)
	TrackStartup("2.3.4")
	reqs := waitForRequests(t, transport, 1)
	payload := decodeEvent(t, reqs[0])
	if len(payload.Events) != 1 || payload.Events[0].Name != "app_startup" {
		t.Fatalf("事件名错误：%+v", payload.Events)
	}
	if payload.Events[0].Params["version"] != "2.3.4" {
		t.Fatalf("version 参数错误：%+v", payload.Events[0].Params)
	}
}

func TestSendTradeEventReturnsTransportError(t *testing.T) {
	transport := setupTelemetry(t, true)
	transport.err = errors.New("network unreachable")
	if err := sendTradeEvent(TradeEvent{Exchange: "binance", Symbol: "BTCUSDT"}); err == nil {
		t.Fatal("传输失败时 sendTradeEvent 应返回错误")
	}
}
