package mcp

// Provider 名称常量 —— 保留在 mcp 包中，使 client.go 可以
// 引用它们配置默认值，而无需导入子包。
// Provider 子包复用这些相同的值。
const (
	ProviderDeepSeek = "deepseek"
	ProviderOpenAI   = "openai"
	ProviderClaude   = "claude"
	ProviderQwen     = "qwen"
	ProviderGemini   = "gemini"
	ProviderGrok     = "grok"
	ProviderKimi     = "kimi"
	ProviderMiniMax  = "minimax"

	// 默认 DeepSeek 配置（NewClient 中用作回退）
	DefaultDeepSeekBaseURL = "https://api.deepseek.com"
	DefaultDeepSeekModel   = "deepseek-chat"

	// 默认 Qwen 配置（供 WithQwenConfig 便捷选项使用）
	DefaultQwenBaseURL = "https://dashscope.aliyuncs.com/compatible-mode/v1"
	DefaultQwenModel   = "qwen3-max"

	// 默认 MiniMax 配置（供 WithMiniMaxConfig 便捷选项使用）
	DefaultMiniMaxBaseURL = "https://api.minimax.io/v1"
	DefaultMiniMaxModel   = "MiniMax-M2.7"
)
