package mcp

import "net/http"

// ClientHooks 是用于实现按 provider 分派的接口，
// 以弥补 Go 缺少虚方法的不足。
//
// 每个方法都可由嵌入结构体重写（例如 provider.ClaudeClient）。
// 基础 *Client 提供 OpenAI 兼容默认值；采用不同协议格式的 provider
// （Anthropic、Gemini 原生等）只重写
// 有差异的部分。client.go 中所有调用路径方法都会通过 c.Hooks 调用它们，
// 确保运行时总能使用重写版本。
type ClientHooks interface {
	// ── 简单的 CallWithMessages 路径 ────────────────────────────────────────
	Call(systemPrompt, userPrompt string) (string, error)
	BuildMCPRequestBody(systemPrompt, userPrompt string) map[string]any

	// ── 共享请求流程 ─────────────────────────────────────────────
	BuildUrl() string
	BuildRequest(url string, jsonData []byte) (*http.Request, error)
	SetAuthHeader(reqHeaders http.Header)
	MarshalRequestBody(requestBody map[string]any) ([]byte, error)

	// ── 高级（Request 对象）路径 ──────────────────────────────────────
	// BuildRequestBodyFromRequest 将 *Request 转换为 provider 的
	// 原生协议格式 map。
	BuildRequestBodyFromRequest(req *Request) map[string]any

	// ParseMCPResponse 从非流式响应体中提取纯文本回复。
	// （响应体。）
	ParseMCPResponse(body []byte) (string, error)

	// ParseMCPResponseFull 同时提取文本和工具调用。
	ParseMCPResponseFull(body []byte) (*LLMResponse, error)

	IsRetryableError(err error) bool
}
