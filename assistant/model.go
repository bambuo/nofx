package assistant

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"nofx/security"
	"nofx/store"

	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/model/anthropicmodel"
	"google.golang.org/adk/v2/model/openaimodel"
)

type providerDefaults struct {
	baseURL string
	model   string
}

var assistantProviderDefaults = map[string]providerDefaults{
	"deepseek": {baseURL: "https://api.deepseek.com", model: "deepseek-chat"},
	"openai":   {baseURL: "https://api.openai.com/v1", model: "gpt-5.4"},
	"claude":   {baseURL: "https://api.anthropic.com/v1", model: "claude-opus-4-6"},
	"qwen":     {baseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1", model: "qwen3-max"},
	"gemini":   {baseURL: "https://generativelanguage.googleapis.com/v1beta/openai", model: "gemini-3.1-pro"},
	"grok":     {baseURL: "https://api.x.ai/v1", model: "grok-3-latest"},
	"kimi":     {baseURL: "https://api.moonshot.ai/v1", model: "moonshot-v1-auto"},
	"minimax":  {baseURL: "https://api.minimax.io/v1", model: "MiniMax-M2.7"},
}

var providerEnvKeys = map[string]string{
	"deepseek": "DEEPSEEK_API_KEY",
	"openai":   "OPENAI_API_KEY",
	"claude":   "ANTHROPIC_API_KEY",
	"gemini":   "GEMINI_API_KEY",
	"grok":     "XAI_API_KEY",
	"kimi":     "MOONSHOT_API_KEY",
	"minimax":  "MINIMAX_API_KEY",
	"qwen":     "DASHSCOPE_API_KEY",
}

func modelNameFor(m *store.AIModel) string {
	if m == nil {
		return ""
	}
	if v := strings.TrimSpace(m.CustomModelName); v != "" {
		return v
	}
	provider := strings.ToLower(strings.TrimSpace(m.Provider))
	if v, ok := assistantProviderDefaults[provider]; ok {
		return v.model
	}
	return ""
}

func apiKeyFor(m *store.AIModel) string {
	if m == nil {
		return ""
	}
	if key := strings.TrimSpace(string(m.APIKey)); key != "" {
		return key
	}
	provider := strings.ToLower(strings.TrimSpace(m.Provider))
	if env, ok := providerEnvKeys[provider]; ok {
		return strings.TrimSpace(os.Getenv(env))
	}
	return ""
}

func modelUsable(m *store.AIModel) bool {
	if m == nil || !m.Enabled || apiKeyFor(m) == "" {
		return false
	}
	provider := strings.ToLower(strings.TrimSpace(m.Provider))
	if _, ok := assistantProviderDefaults[provider]; ok {
		return true
	}
	return strings.TrimSpace(m.CustomAPIURL) != "" && modelNameFor(m) != ""
}

// newConfiguredModel builds a native ADK model connector from the user's
// existing AI model configuration. OpenAI-compatible providers use Chat
// Completions because that is the common surface exposed by the configured
// base URLs; Anthropic uses its native Messages connector.
func newConfiguredModel(ctx context.Context, m *store.AIModel) (model.LLM, error) {
	if !modelUsable(m) {
		return nil, ErrModelNotUsable
	}
	provider := strings.ToLower(strings.TrimSpace(m.Provider))
	name := modelNameFor(m)
	key := apiKeyFor(m)
	baseURL := strings.TrimSpace(m.CustomAPIURL)
	if baseURL == "" {
		if d, ok := assistantProviderDefaults[provider]; ok {
			baseURL = d.baseURL
		}
	}
	if name == "" {
		return nil, fmt.Errorf("%w: model name is empty", ErrModelNotUsable)
	}
	httpClient := security.SafeHTTPClient(120 * time.Second)
	if provider == "claude" {
		return anthropicmodel.NewModel(ctx, name, anthropicmodel.ClientConfig{
			Backend:    anthropicmodel.BackendAnthropic,
			APIKey:     key,
			BaseURL:    baseURL,
			HTTPClient: httpClient,
			MaxTokens:  2048,
		})
	}
	return openaimodel.NewModel(ctx, name, &openaimodel.ClientConfig{
		APIKey:     key,
		BaseURL:    baseURL,
		HTTPClient: httpClient,
		API:        openaimodel.APIChatCompletions,
	})
}
