package mcp

import (
	"context"
	"time"
)

// ClientEmbedder 由嵌入 *Client 的 provider 类型实现，
// 以便通用地提取底层基础客户端（例如用于克隆）。
type ClientEmbedder interface {
	BaseClient() *Client
}

// AIClient 公开的 AI 客户端接口（供外部使用）
type AIClient interface {
	SetAPIKey(apiKey string, customURL string, customModel string)
	SetTimeout(timeout time.Duration)
	CallWithMessages(systemPrompt, userPrompt string) (string, error)
	CallWithRequest(req *Request) (string, error)
	// CallWithRequestStream 通过 SSE 流式返回 LLM 响应。
	// onChunk 接收截至当前的完整累积文本（而非原始增量）。
	// 完成后返回完整最终文本。
	CallWithRequestStream(req *Request, onChunk func(string)) (string, error)
	// CallWithRequestFull 同时返回文本内容和工具调用。
	// 请求包含 Tools 时使用 —— LLM 可能回复
	// 纯文本（LLMResponse.Content）或工具调用
	// （LLMResponse.ToolCalls），但不会同时返回二者。
	CallWithRequestFull(req *Request) (*LLMResponse, error)
}

// ContextAIClient 是支持请求级取消的 AI 客户端能力。保留 AIClient 的旧方法
// 供既有调用者平滑迁移；交易运行时必须优先使用带 context 的入口。
type ContextAIClient interface {
	CallWithMessagesContext(ctx context.Context, systemPrompt, userPrompt string) (string, error)
}

// CallWithMessagesContext 调用支持取消的客户端；旧测试桩未实现该能力时，
// 在调用前检查 context，并在返回后优先报告取消原因。
func CallWithMessagesContext(ctx context.Context, client AIClient, systemPrompt, userPrompt string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if contextual, ok := client.(ContextAIClient); ok {
		return contextual.CallWithMessagesContext(ctx, systemPrompt, userPrompt)
	}
	result, err := client.CallWithMessages(systemPrompt, userPrompt)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return "", ctxErr
	}
	return result, err
}
