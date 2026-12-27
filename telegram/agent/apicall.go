package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"nofx/logger"
	"regexp"
	"strings"
	"time"
)

// apiCallTool 向 NOFX API 服务器执行 HTTP 请求。
// 这是代理可用的唯一工具。
type apiCallTool struct {
	baseURL string
	token   string
	client  *http.Client
}

// apiRequest 保存从 LLM 的 api_request 工具调用中解码的参数。
type apiRequest struct {
	Method string         `json:"method"`
	Path   string         `json:"path"`
	Body   map[string]any `json:"body"`
	// ConfirmToken 携带 409 confirmation_required 预览返回的令牌，
	// 用于在用户明确确认后重放同一请求。
	ConfirmToken string `json:"confirm_token,omitempty"`
}

// allowedRoute 是 LLM 工具允许列表中的一项。机器人代理使用
// 真实用户 JWT 运行，因此必须默认拒绝：未列出的任何路径都会在
// 发起 HTTP 调用前被拒绝。这可防止提示词注入（通过注入 LLM 上下文的
// 账户名、策略名等）胁迫机器人
// 修改用户密码、替换交易所凭据，或
// 将 LLM API 密钥指向攻击者控制的 URL。
type allowedRoute struct {
	method  string
	pattern *regexp.Regexp
}

// botAPIAllowlist 列出 Telegram LLM 代理允许
// 调用的端点。此列表应保持精简并默认拒绝。如需授予机器人访问
// 新端点的权限，请在此明确添加条目 —— 绝不要放宽通配符。
//
// 明确禁止（未经人工介入确认流程，绝不可添加）：
// （确认流程）
//   - PUT  /api/user/password   （接管密码）
//   - PUT  /api/models          （替换 LLM API 密钥和端点 → 数据外泄）
//   - POST/PUT/DELETE /api/exchanges*  （替换交易所凭据 → 盗空资金）
//   - 账户恢复（密码重置/清空账户）特意只提供
//     CLI 入口（`nofx reset-password` / `nofx reset-account`），没有
//     HTTP 端点，因此机器人无法访问
//   - POST /api/telegram/*（重新绑定机器人）
var botAPIAllowlist = []allowedRoute{
	// 向用户展示状态的只读端点。
	{"GET", regexp.MustCompile(`^/api/health$`)},
	{"GET", regexp.MustCompile(`^/api/config$`)},
	{"GET", regexp.MustCompile(`^/api/supported-models$`)},
	{"GET", regexp.MustCompile(`^/api/supported-exchanges$`)},
	{"GET", regexp.MustCompile(`^/api/models$`)},
	{"GET", regexp.MustCompile(`^/api/exchanges$`)},
	{"GET", regexp.MustCompile(`^/api/exchanges/account-state$`)},
	{"GET", regexp.MustCompile(`^/api/strategies(/[^/]+)?$`)},
	{"GET", regexp.MustCompile(`^/api/strategies/active$`)},
	{"GET", regexp.MustCompile(`^/api/strategies/default-config$`)},
	{"GET", regexp.MustCompile(`^/api/strategies/public$`)},
	{"GET", regexp.MustCompile(`^/api/my-traders$`)},
	{"GET", regexp.MustCompile(`^/api/traders$`)},
	{"GET", regexp.MustCompile(`^/api/traders/[^/]+/config$`)},
	{"GET", regexp.MustCompile(`^/api/traders/[^/]+/public-config$`)},
	{"GET", regexp.MustCompile(`^/api/traders/[^/]+/grid-risk$`)},
	{"GET", regexp.MustCompile(`^/api/competition$`)},
	{"GET", regexp.MustCompile(`^/api/top-traders$`)},
	{"GET", regexp.MustCompile(`^/api/equity-history$`)},
	{"GET", regexp.MustCompile(`^/api/klines$`)},
	{"GET", regexp.MustCompile(`^/api/symbols$`)},
	{"GET", regexp.MustCompile(`^/api/status$`)},
	{"GET", regexp.MustCompile(`^/api/account$`)},
	{"GET", regexp.MustCompile(`^/api/positions$`)},
	{"GET", regexp.MustCompile(`^/api/positions/history$`)},
	{"GET", regexp.MustCompile(`^/api/trades$`)},
	{"GET", regexp.MustCompile(`^/api/orders$`)},
	{"GET", regexp.MustCompile(`^/api/orders/[^/]+/fills$`)},
	{"GET", regexp.MustCompile(`^/api/open-orders$`)},
	{"GET", regexp.MustCompile(`^/api/decisions$`)},
	{"GET", regexp.MustCompile(`^/api/decisions/latest$`)},
	{"GET", regexp.MustCompile(`^/api/statistics$`)},
	{"GET", regexp.MustCompile(`^/api/ai-costs$`)},
	{"GET", regexp.MustCompile(`^/api/ai-costs/summary$`)},

	// 写端点 —— 交易员和策略生命周期。它们允许机器人按用户要求创建
	// 交易员和策略，并启动/停止它们。但不包括
	// 任何修改凭据、密码或指向外部服务的指针
	// （LLM API URL、交易所 API 密钥、Telegram 绑定）的端点。
	// 策略配置会在 API 层由服务端校验风险上限，
	// 因此此处创建/更新策略无法绕过用户的风险
	// boundary.
	{"POST", regexp.MustCompile(`^/api/traders$`)},
	{"PUT", regexp.MustCompile(`^/api/traders/[^/]+$`)},
	{"DELETE", regexp.MustCompile(`^/api/traders/[^/]+$`)},
	{"POST", regexp.MustCompile(`^/api/traders/[^/]+/start$`)},
	{"POST", regexp.MustCompile(`^/api/traders/[^/]+/stop$`)},
	{"POST", regexp.MustCompile(`^/api/traders/[^/]+/sync-balance$`)},
	{"POST", regexp.MustCompile(`^/api/traders/[^/]+/close-position$`)},
	{"PUT", regexp.MustCompile(`^/api/traders/[^/]+/prompt$`)},
	{"PUT", regexp.MustCompile(`^/api/traders/[^/]+/competition$`)},
	{"POST", regexp.MustCompile(`^/api/strategies$`)},
	{"PUT", regexp.MustCompile(`^/api/strategies/[^/]+$`)},
	{"DELETE", regexp.MustCompile(`^/api/strategies/[^/]+$`)},
	{"POST", regexp.MustCompile(`^/api/strategies/[^/]+/activate$`)},
	{"POST", regexp.MustCompile(`^/api/strategies/[^/]+/duplicate$`)},
}

// 当 (method, path) 组合位于 botAPIAllowlist 中时，isPathAllowed 返回 true。
// path 参数应已去除查询字符串。
func isPathAllowed(method, path string) bool {
	for _, r := range botAPIAllowlist {
		if r.method == method && r.pattern.MatchString(path) {
			return true
		}
	}
	return false
}

func newAPICallTool(port int, token string) *apiCallTool {
	return &apiCallTool{
		baseURL: fmt.Sprintf("http://127.0.0.1:%d", port),
		token:   token,
		client:  &http.Client{Timeout: 30 * time.Second},
	}
}

// execute 调用 API，并将响应作为字符串返回供 LLM 使用。
func (t *apiCallTool) execute(req *apiRequest) string {
	if req.Method == "" || req.Path == "" {
		return "error: method and path are required"
	}
	if !strings.HasPrefix(req.Path, "/") {
		req.Path = "/" + req.Path
	}

	// 安全：强制执行默认拒绝的允许列表。否则，经由用户可控字段
	// （account_name、策略名、交易员名）的提示词注入
	// 可能胁迫 LLM 使用机器人的 JWT 调用敏感端点，
	// 例如 PUT /api/user/password 或 PUT /api/exchanges。
	method := strings.ToUpper(req.Method)
	pathOnly := req.Path
	if i := strings.IndexByte(pathOnly, '?'); i >= 0 {
		pathOnly = pathOnly[:i]
	}
	if !isPathAllowed(method, pathOnly) {
		logger.Warnf("Agent：已阻止不允许的工具调用 %s %s（路径不在 botAPIAllowlist 中）", method, pathOnly)
		return fmt.Sprintf(
			`{"error":"endpoint not allowed for the chat agent","method":%q,"path":%q,"hint":"ask the user to perform this action in the web UI"}`,
			method, pathOnly,
		)
	}

	var bodyReader io.Reader
	if req.Method != "GET" && len(req.Body) > 0 {
		b, err := json.Marshal(req.Body)
		if err != nil {
			return fmt.Sprintf("error marshaling body: %v", err)
		}
		bodyReader = bytes.NewReader(b)
	}

	httpReq, err := http.NewRequest(req.Method, t.baseURL+req.Path, bodyReader)
	if err != nil {
		return fmt.Sprintf("error creating request: %v", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+t.token)
	if token := strings.TrimSpace(req.ConfirmToken); token != "" {
		httpReq.Header.Set("X-Confirm-Token", token)
	}

	resp, err := t.client.Do(httpReq)
	if err != nil {
		return fmt.Sprintf("API call failed: %v", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Sprintf("error reading response: %v", err)
	}

	logger.Infof("Agent API 调用：%s %s -> %d", req.Method, req.Path, resp.StatusCode)

	if resp.StatusCode >= 400 {
		return fmt.Sprintf("API error %d: %s", resp.StatusCode, string(body))
	}

	// 美化 JSON 输出，提升 LLM 可读性
	var v any
	if json.Unmarshal(body, &v) == nil {
		if pretty, err := json.MarshalIndent(v, "", "  "); err == nil {
			return string(pretty)
		}
	}
	return string(body)
}
