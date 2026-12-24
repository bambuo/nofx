package agent

import (
	"encoding/json"
	"fmt"
	"nofx/auth"
	"nofx/logger"
	"nofx/mcp"
	"nofx/telegram/session"
	"strings"
)

const maxIterations = 10

// apiRequestTool 是向 LLM 暴露的唯一工具。
// 原生函数调用的含义是 LLM 返回 ToolCalls 或 Content 之一，绝不会同时返回二者。
// 这从结构上杜绝了旁白：文本不能与工具调用同时出现。
var apiRequestTool = mcp.Tool{
	Type: "function",
	Function: mcp.FunctionDef{
		Name:        "api_request",
		Description: "Call the NOFX trading system REST API",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"method": map[string]any{
					"type":        "string",
					"enum":        []string{"GET", "POST", "PUT", "DELETE"},
					"description": "HTTP method",
				},
				"path": map[string]any{
					"type":        "string",
					"description": "API path; include query params in path: /api/positions?trader_id=xxx",
				},
				"body": map[string]any{
					"type":        "object",
					"description": "Request body; use {} for GET requests",
				},
			},
			"required": []string{"method", "path", "body"},
		},
	},
}

// Agent 是面向单个 Telegram 聊天的有状态 AI 代理。
// 它暴露唯一的 "api_request" 工具并循环运行，直到 LLM
// 返回纯文本回复（不含工具调用）。
type Agent struct {
	apiTool      *apiCallTool
	getLLM       func() mcp.AIClient
	memory       *session.Memory
	systemPrompt string
	userID       string
}

// New 为单次聊天会话创建 Agent。
func New(apiPort int, botToken, userID string, getLLM func() mcp.AIClient, systemPrompt string) *Agent {
	return &Agent{
		apiTool:      newAPICallTool(apiPort, botToken),
		getLLM:       getLLM,
		memory:       session.NewMemory(getLLM()),
		systemPrompt: systemPrompt,
		userID:       userID,
	}
}

// GenerateBotToken 为机器人内部 API 调用创建长期有效的 JWT。
// userID 必须与实际注册用户的 ID 一致，使机器人所做的更改
// 在前端可见（共享用户命名空间）。
func GenerateBotToken(userID string) (string, error) {
	return auth.GenerateJWT(userID, "bot@internal")
}

// buildAccountContext 获取实时账户状态（模型、交易所、策略、交易员，
// 以及各交易员的账户摘要和统计数据），并将其格式化为字符串，
// 在每次对话开始时注入 LLM 上下文。
func (a *Agent) buildAccountContext() string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("[Current Account State — User: %s]\n\n", a.userID))

	// ── AI 模型 ─────────────────────────────────────────────────────────────
	modelsRaw := a.apiTool.execute(&apiRequest{Method: "GET", Path: "/api/models"})
	sb.WriteString("## AI Models\n")
	sb.WriteString("⚠️  When creating a trader, use the EXACT \"id\" value below for \"ai_model_id\".\n")
	sb.WriteString("    DO NOT use the \"provider\" field — it is NOT a valid ai_model_id.\n\n")

	var models []struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Provider string `json:"provider"`
		Enabled  bool   `json:"enabled"`
	}
	if err := json.Unmarshal([]byte(modelsRaw), &models); err == nil && len(models) > 0 {
		for _, m := range models {
			status := "disabled"
			if m.Enabled {
				status = "ENABLED"
			}
			sb.WriteString(fmt.Sprintf("  • ai_model_id=\"%s\"  provider=%s  name=%s  [%s]\n", m.ID, m.Provider, m.Name, status))
		}
	} else {
		sb.WriteString(modelsRaw)
	}
	sb.WriteString("\n")

	// ── 交易所 ─────────────────────────────────────────────────────────────
	exchangesRaw := a.apiTool.execute(&apiRequest{Method: "GET", Path: "/api/exchanges"})
	sb.WriteString("## Exchanges\n")
	sb.WriteString("⚠️  Use the EXACT \"id\" value below for \"exchange_id\" when creating a trader.\n\n")

	var exchanges []struct {
		ID           string `json:"id"`
		Name         string `json:"name"`
		ExchangeType string `json:"exchange_type"`
		AccountName  string `json:"account_name"`
		Enabled      bool   `json:"enabled"`
	}
	if err := json.Unmarshal([]byte(exchangesRaw), &exchanges); err == nil && len(exchanges) > 0 {
		for _, e := range exchanges {
			status := "disabled"
			if e.Enabled {
				status = "ENABLED"
			}
			sb.WriteString(fmt.Sprintf("  • exchange_id=\"%s\"  type=%s  account=%s  [%s]\n", e.ID, e.ExchangeType, e.AccountName, status))
		}
	} else {
		sb.WriteString(exchangesRaw)
	}
	sb.WriteString("\n")

	// ── 策略 ────────────────────────────────────────────────────────────
	strategiesRaw := a.apiTool.execute(&apiRequest{Method: "GET", Path: "/api/strategies"})
	sb.WriteString("## Strategies\n")

	var strategies []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(strategiesRaw), &strategies); err == nil && len(strategies) > 0 {
		for _, s := range strategies {
			sb.WriteString(fmt.Sprintf("  • strategy_id=\"%s\"  name=%s\n", s.ID, s.Name))
		}
	} else {
		sb.WriteString(strategiesRaw)
	}
	sb.WriteString("\n")

	// ── 交易员 ───────────────────────────────────────────────────────────────
	tradersRaw := a.apiTool.execute(&apiRequest{Method: "GET", Path: "/api/my-traders"})
	sb.WriteString("## Traders\n")

	var traders []struct {
		TraderID  string `json:"trader_id"`
		Name      string `json:"trader_name"`
		IsRunning bool   `json:"is_running"`
	}
	if err := json.Unmarshal([]byte(tradersRaw), &traders); err == nil && len(traders) > 0 {
		for _, t := range traders {
			status := "stopped"
			if t.IsRunning {
				status = "RUNNING"
			}
			sb.WriteString(fmt.Sprintf("  • trader_id=\"%s\"  name=%s  [%s]\n", t.TraderID, t.Name, status))
		}
	} else {
		sb.WriteString(tradersRaw)
	}
	sb.WriteString("\n")

	// ── 各交易员实时数据（仅运行中的交易员） ────────────────────────────
	for _, t := range traders {
		if !t.IsRunning {
			continue
		}
		acct := a.apiTool.execute(&apiRequest{Method: "GET", Path: "/api/account?trader_id=" + t.TraderID})
		sb.WriteString(fmt.Sprintf("Account [%s]:\n%s\n\n", t.Name, acct))
		stats := a.apiTool.execute(&apiRequest{Method: "GET", Path: "/api/statistics?trader_id=" + t.TraderID})
		sb.WriteString(fmt.Sprintf("Statistics [%s]:\n%s\n\n", t.Name, stats))
	}

	return sb.String()
}

// Run 通过原生函数调用代理循环处理一条用户消息。
//
// Architecture:
//   - LLM 会同时收到 api_request 工具定义和对话历史。
//   - LLM 响应为 ToolCalls（执行 API）或 Content（最终回复）之一 —— 绝不会同时包含二者。
//     协议强制保证这一点：从结构上不可能出现旁白。
//   - 循环持续进行，直到 LLM 返回纯文本回复（不含工具调用）。
//
// 对话的第一条消息会获取并注入实时账户状态。
// onChunk 可选；设置后会用完整的最终回复文本调用一次。
func (a *Agent) Run(userMessage string, onChunk func(string)) string {
	llm := a.getLLM()
	if llm == nil {
		return "AI assistant unavailable. Please configure an AI model in the Web UI."
	}

	// 构建初始用户消息：首轮前置账户状态，后续轮次前置历史记录。
	histCtx := a.memory.BuildContext()
	var firstUserContent string
	if histCtx == "" {
		accountCtx := a.buildAccountContext()
		firstUserContent = accountCtx + "\n[User Message]\n" + userMessage
	} else {
		firstUserContent = histCtx + "\n---\nUser: " + userMessage
	}

	turnMsgs := []mcp.Message{mcp.NewUserMessage(firstUserContent)}

	for i := range maxIterations {
		req, err := mcp.NewRequestBuilder().
			WithSystemPrompt(a.systemPrompt).
			AddConversationHistory(turnMsgs).
			AddTool(apiRequestTool).
			WithToolChoice("auto").
			Build()
		if err != nil {
			logger.Errorf("Agent: failed to build request: %v", err)
			break
		}

		resp, err := llm.CallWithRequestFull(req)
		if err != nil {
			logger.Errorf("Agent: LLM call failed (iteration %d): %v", i+1, err)
			return "AI assistant temporarily unavailable. Please try again."
		}

		// 没有工具调用 → LLM 返回了最终文本回复。
		if len(resp.ToolCalls) == 0 {
			reply := strings.TrimSpace(resp.Content)
			if onChunk != nil {
				onChunk(reply)
			}
			a.memory.Add("user", userMessage)
			a.memory.Add("assistant", reply)
			return reply
		}

		// 工具调用迭代 —— 显示思考指示器。
		if onChunk != nil {
			onChunk("⏳")
		}

		// 追加携带工具调用的 assistant 消息（不含 content 字段）。
		turnMsgs = append(turnMsgs, mcp.Message{
			Role:      "assistant",
			ToolCalls: resp.ToolCalls,
		})

		// 执行每个工具调用，并将结果追加为 tool 消息。
		for _, tc := range resp.ToolCalls {
			var apiReq apiRequest
			if err := json.Unmarshal([]byte(tc.Function.Arguments), &apiReq); err != nil {
				logger.Errorf("Agent: invalid tool args for call %s: %v", tc.ID, err)
				turnMsgs = append(turnMsgs, mcp.Message{
					Role:       "tool",
					ToolCallID: tc.ID,
					Content:    fmt.Sprintf(`{"error":"invalid arguments: %s"}`, err.Error()),
				})
				continue
			}
			logger.Infof("Agent: iter=%d tool=%s %s %s", i+1, tc.ID, apiReq.Method, apiReq.Path)
			result := a.apiTool.execute(&apiReq)
			turnMsgs = append(turnMsgs, mcp.Message{
				Role:       "tool",
				ToolCallID: tc.ID,
				Content:    result,
			})
		}
	}

	// 安全保护：已达到最大迭代次数。
	logger.Warnf("Agent: max iterations (%d) reached for message: %q", maxIterations, userMessage)
	reply := "Operation completed. Please check your account for the latest status."
	a.memory.Add("user", userMessage)
	a.memory.Add("assistant", reply)
	return reply
}

// ResetMemory 清空对话历史（在 /start 时调用）。
func (a *Agent) ResetMemory() {
	a.memory.ResetFull()
}
