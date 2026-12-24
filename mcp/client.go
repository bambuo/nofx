package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	ProviderCustom = "custom"

	MCPClientTemperature = 0.5
)

var (
	DefaultTimeout = 120 * time.Second

	MaxRetryTimes = 3

	retryableErrors = []string{
		"EOF",
		"timeout",
		"connection reset",
		"connection refused",
		"temporary failure",
		"no such host",
		"stream error",   // HTTP/2 流错误
		"INTERNAL_ERROR", // 服务器内部错误
		"status 429",     // 速率限制 / 上游网关限流
		"rate_limit_error",
		"upstream_empty_output",
		"status 502", // 网关错误
		"status 503", // 服务不可用
		"status 520", // Cloudflare 源站错误
		"status 524", // Cloudflare 超时
	}

	// 每次 AI 请求后调用 TokenUsageCallback，传入 token 用量信息
	TokenUsageCallback func(usage TokenUsage)
)

// TokenUsage 表示 AI API 响应中的 token 用量
type TokenUsage struct {
	Provider         string
	Model            string
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
}

// Client AI API 配置
type Client struct {
	Provider   string
	APIKey     string
	BaseURL    string
	Model      string
	UseFullURL bool // 是否使用完整 URL（不追加 /chat/completions）
	MaxTokens  int  // AI 响应的最大 token 数

	HTTPClient *http.Client // 导出供子包使用
	Log        Logger       // 导出供子包使用
	Cfg        *Config      // 导出供子包使用

	// Hooks 用于实现动态分派（多态）
	// 当 provider.DeepSeekClient 嵌入 Client 时，Hooks 指向 DeepSeekClient
	// 这样 Call() 中调用的方法会自动分派到重写版本
	Hooks ClientHooks
}

// New 创建默认客户端（向后兼容）
//
// 已弃用：推荐使用 NewClient(...opts) 以获得更好的灵活性
func New() AIClient {
	return NewClient()
}

// NewClient 创建客户端（支持选项模式）
//
// 用法示例：
//
//	// 基本用法（向后兼容）
//	示例代码：client := mcp.NewClient()
//
//	// 自定义日志器
//	示例代码：client := mcp.NewClient(mcp.WithLogger(customLogger))
//
//	// 自定义超时
//	示例代码：client := mcp.NewClient(mcp.WithTimeout(60*time.Second))
//
//	// 组合多个选项
//	示例代码：client := mcp.NewClient(
//	    示例代码：mcp.WithDeepSeekConfig("sk-xxx"),
//	    示例代码：mcp.WithLogger(customLogger),
//	    示例代码：mcp.WithTimeout(60*time.Second),
//	)
func NewClient(opts ...ClientOption) AIClient {
	// 1. 创建默认配置
	cfg := DefaultConfig()

	// 2. 应用用户选项
	for _, opt := range opts {
		opt(cfg)
	}

	// 3. 创建客户端实例
	client := &Client{
		Provider:   cfg.Provider,
		APIKey:     cfg.APIKey,
		BaseURL:    cfg.BaseURL,
		Model:      cfg.Model,
		MaxTokens:  cfg.MaxTokens,
		UseFullURL: cfg.UseFullURL,
		HTTPClient: cfg.HTTPClient,
		Log:        cfg.Logger,
		Cfg:        cfg,
	}

	// 4. 设置默认 Provider（如未设置）
	if client.Provider == "" {
		client.Provider = ProviderDeepSeek
		client.BaseURL = DefaultDeepSeekBaseURL
		client.Model = DefaultDeepSeekModel
	}

	// 5. 将 hooks 指向自身
	client.Hooks = client

	return client
}

// SetCustomAPI 设置自定义 OpenAI 兼容 API
func (client *Client) SetAPIKey(apiKey, apiURL, customModel string) {
	client.Provider = ProviderCustom
	client.APIKey = apiKey

	// 检查 URL 是否以 # 结尾，是则使用完整 URL（不追加 /chat/completions）
	if before, ok := strings.CutSuffix(apiURL, "#"); ok {
		client.BaseURL = before
		client.UseFullURL = true
	} else {
		client.BaseURL = apiURL
		client.UseFullURL = false
	}

	client.Model = customModel
}

func (client *Client) SetTimeout(timeout time.Duration) {
	client.HTTPClient.Timeout = timeout
}

// CallWithMessages 模板方法 —— 固定重试流程（不可重写）
func (client *Client) CallWithMessages(systemPrompt, userPrompt string) (string, error) {
	return client.CallWithMessagesContext(context.Background(), systemPrompt, userPrompt)
}

// CallWithMessagesContext 与 CallWithMessages 执行相同的多协议请求与重试流程，
// 但 HTTP 请求、重试等待和流式响应都可随调用方 context 立即取消。
func (client *Client) CallWithMessagesContext(ctx context.Context, systemPrompt, userPrompt string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if client.APIKey == "" {
		return "", fmt.Errorf("AI API key not set, please call SetAPIKey first")
	}

	// 固定重试流程
	var lastErr error
	maxRetries := client.Cfg.MaxRetries

	for attempt := 1; attempt <= maxRetries; attempt++ {
		if attempt > 1 {
			client.Log.Warnf("⚠️  AI API 调用失败，正在重试（%d/%d）...", attempt, maxRetries)
		}

		// 调用固定的单次请求流程
		result, err := client.callWithContext(ctx, systemPrompt, userPrompt)
		if err == nil {
			if attempt > 1 {
				client.Log.Infof("✓ AI API 重试成功")
			}
			return result, nil
		}

		lastErr = err
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		// 通过 hooks 检查错误是否可重试（支持自定义重试策略）
		if !client.Hooks.IsRetryableError(err) {
			return "", err
		}

		// 重试前等待
		if attempt < maxRetries {
			waitTime := client.Cfg.RetryWaitBase * time.Duration(attempt)
			client.Log.Infof("⏳ 重试前等待 %v...", waitTime)
			if err := sleepWithContext(ctx, waitTime); err != nil {
				return "", err
			}
		}
	}

	return "", fmt.Errorf("still failed after %d retries: %w", maxRetries, lastErr)
}

func (client *Client) SetAuthHeader(reqHeader http.Header) {
	reqHeader.Set("Authorization", fmt.Sprintf("Bearer %s", client.APIKey))
}

func (client *Client) BuildMCPRequestBody(systemPrompt, userPrompt string) map[string]any {
	// 构建消息数组
	messages := []map[string]string{}

	// 如果存在系统提示词则添加系统消息
	if systemPrompt != "" {
		messages = append(messages, map[string]string{
			"role":    "system",
			"content": systemPrompt,
		})
	}
	// 添加用户消息
	messages = append(messages, map[string]string{
		"role":    "user",
		"content": userPrompt,
	})

	// 守卫：如果消息会超出模型上下文窗口则截断
	if client.Cfg.MaxContext > 0 {
		truncated, removed := truncateMessages(messages, client.Cfg.MaxContext, client.MaxTokens)
		if removed > 0 {
			client.Log.Warnf("⚠️  [%s] 上下文防护：已截断最早的 %d 条消息，以满足 %d token 上限",
				client.String(), removed, client.Cfg.MaxContext)
			messages = truncated
		}
	}

	// 构建请求体
	requestBody := map[string]any{
		"model":       client.Model,
		"messages":    messages,
		"temperature": client.Cfg.Temperature, // 使用配置的 temperature
	}
	// OpenAI 较新模型使用 max_completion_tokens 而非 max_tokens
	if client.Provider == ProviderOpenAI {
		requestBody["max_completion_tokens"] = client.MaxTokens
	} else {
		requestBody["max_tokens"] = client.MaxTokens
	}
	return requestBody
}

// MarshalRequestBody 可用于序列化请求体且可被重写
func (client *Client) MarshalRequestBody(requestBody map[string]any) ([]byte, error) {
	jsonData, err := json.Marshal(requestBody)
	if err != nil {
		return nil, fmt.Errorf("failed to serialize request: %w", err)
	}
	return jsonData, nil
}

func (client *Client) ParseMCPResponse(body []byte) (string, error) {
	r, err := client.ParseMCPResponseFull(body)
	if err != nil {
		return "", err
	}
	return r.Content, nil
}

// ParseMCPResponseFull 解析 OpenAI 格式响应体并同时返回
// 文本内容与任意工具调用。
func (client *Client) ParseMCPResponseFull(body []byte) (*LLMResponse, error) {
	var result struct {
		Choices []struct {
			Message struct {
				Content          string     `json:"content"`
				ReasoningContent string     `json:"reasoning_content"`
				ToolCalls        []ToolCall `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
			TotalTokens      int `json:"total_tokens"`
		} `json:"usage"`
	}

	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("failed to parse response: %w", err)
	}

	if len(result.Choices) == 0 {
		return nil, fmt.Errorf("API returned empty response")
	}

	// 如设置了回调则报告 token 用量
	if TokenUsageCallback != nil && result.Usage.TotalTokens > 0 {
		TokenUsageCallback(TokenUsage{
			Provider:         client.Provider,
			Model:            client.Model,
			PromptTokens:     result.Usage.PromptTokens,
			CompletionTokens: result.Usage.CompletionTokens,
			TotalTokens:      result.Usage.TotalTokens,
		})
	}

	msg := result.Choices[0].Message
	return &LLMResponse{
		Content:          msg.Content,
		ReasoningContent: msg.ReasoningContent,
		ToolCalls:        msg.ToolCalls,
	}, nil
}

func (client *Client) BuildUrl() string {
	if client.UseFullURL {
		return client.BaseURL
	}
	return fmt.Sprintf("%s/chat/completions", client.BaseURL)
}

func (client *Client) BuildRequest(url string, jsonData []byte) (*http.Request, error) {
	// 创建 HTTP 请求
	req, err := http.NewRequest("POST", url, bytes.NewBuffer(jsonData))
	if err != nil {
		return nil, fmt.Errorf("fail to build request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")

	// 通过 hooks 设置认证请求头（支持重写）
	client.Hooks.SetAuthHeader(req.Header)

	return req, nil
}

func contextFromRequest(req *Request) context.Context {
	if req != nil && req.Ctx != nil {
		return req.Ctx
	}
	return context.Background()
}

func (client *Client) buildHTTPRequestWithContext(ctx context.Context, url string, jsonData []byte) (*http.Request, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	httpReq, err := client.Hooks.BuildRequest(url, jsonData)
	if err != nil {
		return nil, err
	}
	return httpReq.WithContext(ctx), nil
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if ctx == nil {
		ctx = context.Background()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// 执行单次 AI API 调用（固定流程，不可重写）
func (client *Client) Call(systemPrompt, userPrompt string) (string, error) {
	return client.callWithContext(context.Background(), systemPrompt, userPrompt)
}

func (client *Client) callWithContext(ctx context.Context, systemPrompt, userPrompt string) (string, error) {
	if err := contextErr(ctx); err != nil {
		return "", err
	}
	// 输出当前 AI 配置
	client.Log.Infof("📡 [%s] 请求 AI 服务器：BaseURL：%s", client.String(), client.BaseURL)
	client.Log.Debugf("[%s] 使用完整 URL：%v", client.String(), client.UseFullURL)
	if len(client.APIKey) > 8 {
		client.Log.Debugf("[%s]   API 密钥：%s...%s", client.String(), client.APIKey[:4], client.APIKey[len(client.APIKey)-4:])
	}

	// 步骤 1：构建请求体（通过 hooks 动态分派）
	requestBody := client.Hooks.BuildMCPRequestBody(systemPrompt, userPrompt)

	// 步骤 2：序列化请求体（通过 hooks 动态分派）
	jsonData, err := client.Hooks.MarshalRequestBody(requestBody)
	if err != nil {
		return "", err
	}

	// 步骤 3：构建 URL（通过 hooks 动态分派）
	url := client.Hooks.BuildUrl()
	client.Log.Infof("📡 [MCP %s] 请求 URL：%s", client.String(), url)

	// 步骤 4：创建绑定调用方 context 的 HTTP 请求（固定逻辑）
	req, err := client.buildHTTPRequestWithContext(ctx, url, jsonData)
	if err != nil {
		return "", fmt.Errorf("failed to create request: %w", err)
	}

	// 步骤 5：发送 HTTP 请求（固定逻辑）
	resp, err := client.HTTPClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	// 步骤 6：读取响应体（固定逻辑）
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		return "", fmt.Errorf("failed to read response: %w", err)
	}

	// 步骤 7：检查 HTTP 状态码（固定逻辑）
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("API returned error (status %d): %s", resp.StatusCode, string(body))
	}

	// 步骤 8：解析响应（通过 hooks 动态分派）
	result, err := client.Hooks.ParseMCPResponse(body)
	if err != nil {
		return "", fmt.Errorf("fail to parse AI server response: %w", err)
	}

	return result, nil
}

func contextErr(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
		return nil
	}
}

func (client *Client) String() string {
	return fmt.Sprintf("[Provider: %s, Model: %s]",
		client.Provider, client.Model)
}

// BaseClient 返回底层 *Client（满足 ClientEmbedder 接口）。
func (c *Client) BaseClient() *Client { return c }

// IsRetryableError 判断错误是否可重试（网络错误、超时等）
func (client *Client) IsRetryableError(err error) bool {
	errStr := err.Error()
	// 网络错误、超时、EOF 等可以重试
	for _, retryable := range client.Cfg.RetryableErrors {
		if strings.Contains(errStr, retryable) {
			return true
		}
	}
	return false
}

// ============================================================
// 构建器模式 API（高级功能）
// ============================================================

// CallWithRequest 使用 Request 对象调用 AI API（支持高级功能）
func (client *Client) CallWithRequest(req *Request) (string, error) {
	if client.APIKey == "" {
		return "", fmt.Errorf("AI API key not set, please call SetAPIKey first")
	}

	// 如果 Request 中未设置 Model，使用 Client 的 Model
	if req.Model == "" {
		req.Model = client.Model
	}

	// 固定重试流程
	var lastErr error
	maxRetries := client.Cfg.MaxRetries

	for attempt := 1; attempt <= maxRetries; attempt++ {
		if attempt > 1 {
			client.Log.Warnf("⚠️  AI API 调用失败，正在重试（%d/%d）...", attempt, maxRetries)
		}

		// 执行单次请求
		result, err := client.callWithRequest(req)
		if err == nil {
			if attempt > 1 {
				client.Log.Infof("✓ AI API 重试成功")
			}
			return result, nil
		}

		lastErr = err
		// 检查错误是否可重试
		if !client.Hooks.IsRetryableError(err) {
			return "", err
		}

		// 重试前等待
		if attempt < maxRetries {
			waitTime := client.Cfg.RetryWaitBase * time.Duration(attempt)
			client.Log.Infof("⏳ 重试前等待 %v...", waitTime)
			if err := sleepWithContext(contextFromRequest(req), waitTime); err != nil {
				return "", err
			}
		}
	}

	return "", fmt.Errorf("still failed after %d retries: %w", maxRetries, lastErr)
}

// CallWithRequestFull 调用 AI API，同时返回文本内容和工具调用。
func (client *Client) CallWithRequestFull(req *Request) (*LLMResponse, error) {
	if client.APIKey == "" {
		return nil, fmt.Errorf("AI API key not set, please call SetAPIKey first")
	}
	if req.Model == "" {
		req.Model = client.Model
	}

	var lastErr error
	maxRetries := client.Cfg.MaxRetries
	for attempt := 1; attempt <= maxRetries; attempt++ {
		if attempt > 1 {
			client.Log.Warnf("⚠️  AI API 调用失败，正在重试（%d/%d）...", attempt, maxRetries)
		}
		result, err := client.callWithRequestFull(req)
		if err == nil {
			return result, nil
		}
		lastErr = err
		if !client.Hooks.IsRetryableError(err) {
			return nil, err
		}
		if attempt < maxRetries {
			waitTime := client.Cfg.RetryWaitBase * time.Duration(attempt)
			if err := sleepWithContext(contextFromRequest(req), waitTime); err != nil {
				return nil, err
			}
		}
	}
	return nil, fmt.Errorf("still failed after %d retries: %w", maxRetries, lastErr)
}

// callWithRequestFull 执行单次调用并返回 LLMResponse（content + tool calls）。
func (client *Client) callWithRequestFull(req *Request) (*LLMResponse, error) {
	client.Log.Infof("📡 [%s] 请求 AI 服务器（完整）：BaseURL：%s", client.String(), client.BaseURL)

	requestBody := client.Hooks.BuildRequestBodyFromRequest(req)
	jsonData, err := client.Hooks.MarshalRequestBody(requestBody)
	if err != nil {
		return nil, err
	}

	url := client.Hooks.BuildUrl()
	httpReq, err := client.buildHTTPRequestWithContext(contextFromRequest(req), url, jsonData)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := client.HTTPClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("API returned error (status %d): %s", resp.StatusCode, string(body))
	}

	return client.Hooks.ParseMCPResponseFull(body)
}

// callWithRequest 执行单次 AI API 调用（使用 Request 对象）
func (client *Client) callWithRequest(req *Request) (string, error) {
	// 输出当前 AI 配置
	client.Log.Infof("📡 [%s] 使用构建器请求 AI 服务器：BaseURL：%s", client.String(), client.BaseURL)
	client.Log.Debugf("[%s] 消息数量：%d", client.String(), len(req.Messages))

	requestBody := client.Hooks.BuildRequestBodyFromRequest(req)

	jsonData, err := client.Hooks.MarshalRequestBody(requestBody)
	if err != nil {
		return "", err
	}

	url := client.Hooks.BuildUrl()
	client.Log.Infof("📡 [MCP %s] 请求 URL：%s", client.String(), url)

	httpReq, err := client.buildHTTPRequestWithContext(contextFromRequest(req), url, jsonData)
	if err != nil {
		return "", fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := client.HTTPClient.Do(httpReq)
	if err != nil {
		return "", fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("failed to read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("API returned error (status %d): %s", resp.StatusCode, string(body))
	}

	result, err := client.Hooks.ParseMCPResponse(body)
	if err != nil {
		return "", fmt.Errorf("fail to parse AI server response: %w", err)
	}

	return result, nil
}

// BuildRequestBodyFromRequest 根据 Request 对象构建请求体
func (client *Client) BuildRequestBodyFromRequest(req *Request) map[string]any {
	// 将 Message 转换为 API 格式 —— 必须使用 map[string]any 才能支持
	// 工具调用消息（tool_calls、tool_call_id 字段）。
	messages := make([]map[string]any, 0, len(req.Messages))
	for _, msg := range req.Messages {
		m := map[string]any{"role": msg.Role}
		if len(msg.ToolCalls) > 0 {
			// 包含工具调用的 assistant 消息。
			// 为兼容 OpenAI，content 必须为 null 或省略。
			m["tool_calls"] = msg.ToolCalls
		} else if msg.ToolCallID != "" {
			// 工具结果消息（role="tool"）。
			m["tool_call_id"] = msg.ToolCallID
			m["content"] = msg.Content
		} else {
			m["content"] = msg.Content
		}
		// 当 assistant 消息包含思考内容时，DeepSeek 思考模型要求
		// 在多轮对话中回传 reasoning_content。
		if msg.ReasoningContent != "" {
			m["reasoning_content"] = msg.ReasoningContent
		}
		messages = append(messages, m)
	}

	// 守卫：如果消息会超出模型上下文窗口则截断
	maxOut := client.MaxTokens
	if req.MaxTokens != nil {
		maxOut = *req.MaxTokens
	}
	if client.Cfg.MaxContext > 0 {
		truncated, removed := truncateMessagesAny(messages, client.Cfg.MaxContext, maxOut)
		if removed > 0 {
			client.Log.Warnf("⚠️  [%s] 上下文防护：已截断最早的 %d 条消息，以满足 %d token 上限",
				client.String(), removed, client.Cfg.MaxContext)
			messages = truncated
		}
	}

	// 构建基础请求体
	requestBody := map[string]any{
		"model":    req.Model,
		"messages": messages,
	}

	// 添加可选参数（仅添加非 nil 参数）
	if req.Temperature != nil {
		requestBody["temperature"] = *req.Temperature
	} else {
		// 如果 Request 中未设置，使用 Client 配置
		requestBody["temperature"] = client.Cfg.Temperature
	}

	// OpenAI 较新模型使用 max_completion_tokens 而非 max_tokens
	tokenKey := "max_tokens"
	if client.Provider == ProviderOpenAI {
		tokenKey = "max_completion_tokens"
	}
	if req.MaxTokens != nil {
		requestBody[tokenKey] = *req.MaxTokens
	} else {
		// 如果 Request 中未设置，使用 Client 的 MaxTokens
		requestBody[tokenKey] = client.MaxTokens
	}

	if req.TopP != nil {
		requestBody["top_p"] = *req.TopP
	}

	if req.FrequencyPenalty != nil {
		requestBody["frequency_penalty"] = *req.FrequencyPenalty
	}

	if req.PresencePenalty != nil {
		requestBody["presence_penalty"] = *req.PresencePenalty
	}

	if len(req.Stop) > 0 {
		requestBody["stop"] = req.Stop
	}

	if len(req.Tools) > 0 {
		requestBody["tools"] = req.Tools
	}

	if req.ToolChoice != "" {
		requestBody["tool_choice"] = req.ToolChoice
	}

	if req.Stream {
		requestBody["stream"] = true
	}

	return requestBody
}

// CallWithRequestStream 通过 SSE（Server-Sent Events）流式返回 LLM 响应。
// 每收到一个分块后，用截至当前的完整累积文本调用 onChunk。
// 流结束时返回完整最终文本。
//
// 空闲超时：30 秒内没有分块到达则自动取消流。
// 这可防止扫描器在挂起或停滞的连接上无限阻塞。
func (client *Client) CallWithRequestStream(req *Request, onChunk func(string)) (string, error) {
	if client.APIKey == "" {
		return "", fmt.Errorf("AI API key not set")
	}
	if req.Model == "" {
		req.Model = client.Model
	}
	req.Stream = true

	requestBody := client.Hooks.BuildRequestBodyFromRequest(req)
	jsonData, err := client.Hooks.MarshalRequestBody(requestBody)
	if err != nil {
		return "", err
	}

	url := client.Hooks.BuildUrl()
	httpReq, err := client.buildHTTPRequestWithContext(contextFromRequest(req), url, jsonData)
	if err != nil {
		return "", err
	}

	// 空闲超时看门狗：60 秒内没有 SSE 行到达则取消请求。
	// 这使扫描器能够从挂起连接上的无限阻塞 Read 中退出。
	const idleTimeout = 60 * time.Second
	ctx, cancel := context.WithCancel(contextFromRequest(req))
	defer cancel()
	resetCh := make(chan struct{}, 1)
	go func() {
		t := time.NewTimer(idleTimeout)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				cancel() // 空闲超时：终止连接
				return
			case <-resetCh:
				// 收到一行 —— 重置空闲计时器
				if !t.Stop() {
					select {
					case <-t.C:
					default:
					}
				}
				t.Reset(idleTimeout)
			}
		}
	}()

	httpReq = httpReq.WithContext(ctx)
	resp, err := client.HTTPClient.Do(httpReq)
	if err != nil {
		return "", fmt.Errorf("streaming request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("API error (status %d): %s", resp.StatusCode, string(body))
	}

	text, usage, err := ParseSSEStream(resp.Body, onChunk, func() {
		select {
		case resetCh <- struct{}{}:
		default:
		}
	})
	ReportStreamUsage(usage, client.Provider, client.Model)
	return text, err
}

// ParseSSEStream 读取 SSE 响应体，累积文本增量，
// 并在每个分块后用完整累积文本调用 onChunk。
// 如果 onLine 非 nil，在扫描每条原始 SSE 行后调用它
// （用于重置空闲超时看门狗）。
// 返回完整累积文本和解析出的 token 用量（不存在时为 nil）。
func ParseSSEStream(body io.Reader, onChunk func(string), onLine func()) (string, *TokenUsage, error) {
	var accumulated strings.Builder
	var usage *TokenUsage
	scanner := bufio.NewScanner(body)

	for scanner.Scan() {
		if onLine != nil {
			onLine()
		}

		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		data := strings.TrimPrefix(line, "data: ")
		if data == "[DONE]" {
			break
		}

		var chunk struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
				FinishReason *string `json:"finish_reason"`
			} `json:"choices"`
			Usage *struct {
				PromptTokens     int `json:"prompt_tokens"`
				CompletionTokens int `json:"completion_tokens"`
				TotalTokens      int `json:"total_tokens"`
			} `json:"usage,omitempty"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue // 跳过格式错误的分块
		}

		if chunk.Usage != nil && chunk.Usage.TotalTokens > 0 {
			usage = &TokenUsage{
				PromptTokens:     chunk.Usage.PromptTokens,
				CompletionTokens: chunk.Usage.CompletionTokens,
				TotalTokens:      chunk.Usage.TotalTokens,
			}
		}

		if len(chunk.Choices) == 0 {
			continue
		}

		delta := chunk.Choices[0].Delta.Content
		if delta == "" {
			continue
		}

		accumulated.WriteString(delta)
		if onChunk != nil {
			onChunk(accumulated.String())
		}
	}

	if err := scanner.Err(); err != nil {
		return accumulated.String(), usage, fmt.Errorf("stream interrupted: %w", err)
	}

	return accumulated.String(), usage, nil
}

// ReportStreamUsage 使用给定的 usage、provider 和 model 触发 TokenUsageCallback。
// usage 为 nil 或未设置回调时不做任何操作。
func ReportStreamUsage(usage *TokenUsage, provider, model string) {
	if usage == nil || TokenUsageCallback == nil || usage.TotalTokens <= 0 {
		return
	}
	TokenUsageCallback(TokenUsage{
		Provider:         provider,
		Model:            model,
		PromptTokens:     usage.PromptTokens,
		CompletionTokens: usage.CompletionTokens,
		TotalTokens:      usage.TotalTokens,
	})
}
