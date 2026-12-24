package mcp

import "context"

// Message 表示一条对话消息。
// 支持普通消息（Role+Content）、assistant 工具调用消息（ToolCalls），
// 以及工具结果消息（Role="tool"、ToolCallID、Content）。
type Message struct {
	Role             string     `json:"role"`                        // 取值："system"、"user"、"assistant"、"tool"
	Content          string     `json:"content,omitempty"`           // 文本内容（存在 ToolCalls 时省略）
	ReasoningContent string     `json:"reasoning_content,omitempty"` // 思考模型的推理内容（多轮对话中必须回传）
	ToolCalls        []ToolCall `json:"tool_calls,omitempty"`        // assistant 调用工具时设置
	ToolCallID       string     `json:"tool_call_id,omitempty"`      // 在 role="tool" 结果消息上设置
}

// ToolCall 是 LLM 请求的单个函数调用。
type ToolCall struct {
	ID       string           `json:"id"`       // 唯一调用 ID（例如 "call_abc123"）
	Type     string           `json:"type"`     // 始终为 "function"
	Function ToolCallFunction `json:"function"` // 函数名称与 JSON 序列化参数
}

// ToolCallFunction 保存函数名称和原始 JSON 参数字符串。
type ToolCallFunction struct {
	Name      string `json:"name"`      // 函数名称
	Arguments string `json:"arguments"` // JSON 编码的参数对象
}

// LLMResponse 由 CallWithRequestFull 返回，同时携带 assistant
// 文本回复（Content）和任意结构化工具调用（ToolCalls）。
// 格式正确的响应中，两个字段恰好有一个非空。
type LLMResponse struct {
	Content          string     // 纯文本回复（最终答案）
	ReasoningContent string     // 思考模型的推理内容
	ToolCalls        []ToolCall // 结构化工具调用
}

// Tool 表示 AI 可调用的工具/函数
type Tool struct {
	Type     string      `json:"type"`     // 通常为 "function"
	Function FunctionDef `json:"function"` // 函数定义
}

// FunctionDef 函数定义
type FunctionDef struct {
	Name        string         `json:"name"`                  // 函数名称
	Description string         `json:"description,omitempty"` // 函数描述
	Parameters  map[string]any `json:"parameters,omitempty"`  // 参数 schema（JSON Schema）
}

// Request AI API 请求（支持高级功能）
type Request struct {
	// 基本字段
	Model    string    `json:"model"`            // 模型名称
	Messages []Message `json:"messages"`         // 对话消息列表
	Stream   bool      `json:"stream,omitempty"` // 是否流式返回响应

	// 可选参数（用于精细控制）
	Temperature      *float64 `json:"temperature,omitempty"`       // Temperature（0-2），控制随机性
	MaxTokens        *int     `json:"max_tokens,omitempty"`        // 最大 token 数
	TopP             *float64 `json:"top_p,omitempty"`             // 核采样参数（0-1）
	FrequencyPenalty *float64 `json:"frequency_penalty,omitempty"` // 频率惩罚（-2 到 2）
	PresencePenalty  *float64 `json:"presence_penalty,omitempty"`  // 存在惩罚（-2 到 2）
	Stop             []string `json:"stop,omitempty"`              // 停止序列

	// 高级功能
	Tools      []Tool `json:"tools,omitempty"`       // 可用工具列表
	ToolChoice string `json:"tool_choice,omitempty"` // 工具选择策略（"auto"、"none"、{"type": "function", "function": {"name": "xxx"}}）

	// 用于取消的 Context；不参与序列化。
	Ctx context.Context `json:"-"`
}

// NewMessage 创建消息
func NewMessage(role, content string) Message {
	return Message{
		Role:    role,
		Content: content,
	}
}

// NewSystemMessage 创建系统消息
func NewSystemMessage(content string) Message {
	return Message{
		Role:    "system",
		Content: content,
	}
}

// NewUserMessage 创建用户消息
func NewUserMessage(content string) Message {
	return Message{
		Role:    "user",
		Content: content,
	}
}

// NewAssistantMessage 创建 assistant 消息
func NewAssistantMessage(content string) Message {
	return Message{
		Role:    "assistant",
		Content: content,
	}
}
