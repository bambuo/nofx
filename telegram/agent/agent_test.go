package agent

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nofx/mcp"
)

// mockLLM 使用预先编排的 LLMResponse 对象实现 mcp.AIClient。
// 原生函数调用：CallWithRequestFull 是主要方法；
// CallWithRequest 和 CallWithRequestStream 是为满足接口而保留的桩方法。
type mockLLM struct {
	responses []*mcp.LLMResponse
	calls     int
	lastMsgs  []mcp.Message
}

func (m *mockLLM) SetAPIKey(_, _, _ string)   {}
func (m *mockLLM) SetTimeout(_ time.Duration) {}

func (m *mockLLM) CallWithMessages(_, _ string) (string, error) { return "", nil }

func (m *mockLLM) CallWithRequest(req *mcp.Request) (string, error) {
	r, err := m.next()
	if err != nil {
		return "", err
	}
	return r.Content, nil
}

func (m *mockLLM) CallWithRequestStream(req *mcp.Request, onChunk func(string)) (string, error) {
	r, err := m.next()
	if err != nil {
		return "", err
	}
	if onChunk != nil {
		onChunk(r.Content)
	}
	return r.Content, nil
}

func (m *mockLLM) CallWithRequestFull(req *mcp.Request) (*mcp.LLMResponse, error) {
	m.lastMsgs = req.Messages
	return m.next()
}

func (m *mockLLM) next() (*mcp.LLMResponse, error) {
	if m.calls < len(m.responses) {
		r := m.responses[m.calls]
		m.calls++
		return r, nil
	}
	return &mcp.LLMResponse{Content: "OK"}, nil
}

// toolCall 构建包含单次工具调用的模拟 LLM 响应。
func toolCall(id, method, path string, body string) *mcp.LLMResponse {
	if body == "" {
		body = "{}"
	}
	return &mcp.LLMResponse{
		ToolCalls: []mcp.ToolCall{{
			ID:   id,
			Type: "function",
			Function: mcp.ToolCallFunction{
				Name:      "api_request",
				Arguments: fmt.Sprintf(`{"method":%q,"path":%q,"body":%s}`, method, path, body),
			},
		}},
	}
}

// textReply 构建包含纯文本最终答案的模拟 LLM 响应。
func textReply(content string) *mcp.LLMResponse {
	return &mcp.LLMResponse{Content: content}
}

func mockGetLLM(llm *mockLLM) func() mcp.AIClient {
	return func() mcp.AIClient { return llm }
}

const testPrompt = "You are a test assistant."

// mockAPIServer 创建可配置路由处理器的测试 HTTP 服务器。
func mockAPIServer(handlers map[string]string) (*httptest.Server, int) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.Path
		if body, ok := handlers[key]; ok {
			w.Write([]byte(body)) //nolint:errcheck
			return
		}
		// 也尝试仅匹配路径（用于 GET）
		if body, ok := handlers[r.URL.Path]; ok {
			w.Write([]byte(body)) //nolint:errcheck
			return
		}
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`{"error":"not found"}`)) //nolint:errcheck
	}))
	var port int
	fmt.Sscanf(srv.Listener.Addr().String(), "127.0.0.1:%d", &port)
	return srv, port
}

// ── 基础代理行为 ──────────────────────────────────────────────────

// TestAgentDirectReply：LLM 回复文本（无工具调用）—— 一次 LLM 调用。
func TestAgentDirectReply(t *testing.T) {
	llm := &mockLLM{responses: []*mcp.LLMResponse{textReply("Hello! How can I help you?")}}
	a := New(8080, "tok", "test-user", mockGetLLM(llm), testPrompt)

	reply := a.Run("hello", nil)

	if reply != "Hello! How can I help you?" {
		t.Fatalf("unexpected reply: %q", reply)
	}
	if llm.calls != 1 {
		t.Fatalf("expected 1 LLM call, got %d", llm.calls)
	}
}

// TestAgentAPICall：LLM 调用一次工具、获得结果并给出最终回复 —— 两次 LLM 调用。
func TestAgentAPICall(t *testing.T) {
	srv, port := mockAPIServer(map[string]string{
		"/api/my-traders": `[{"trader_id":"t1","trader_name":"BTC Trader","is_running":false}]`,
	})
	defer srv.Close()

	llm := &mockLLM{responses: []*mcp.LLMResponse{
		toolCall("c1", "GET", "/api/my-traders", "{}"),
		textReply("You have one trader: BTC Trader."),
	}}
	a := New(port, "tok", "test-user", mockGetLLM(llm), testPrompt)

	reply := a.Run("list my traders", nil)

	if reply != "You have one trader: BTC Trader." {
		t.Fatalf("unexpected reply: %q", reply)
	}
	if llm.calls != 2 {
		t.Fatalf("expected 2 LLM calls, got %d", llm.calls)
	}
}

// TestAgentMultiStep：LLM 在最终回复前串行调用两次工具 —— 三次 LLM 调用。
func TestAgentMultiStep(t *testing.T) {
	srv, port := mockAPIServer(map[string]string{
		"/api/account":   `{"total_equity":1000}`,
		"/api/positions": `[]`,
	})
	defer srv.Close()

	llm := &mockLLM{responses: []*mcp.LLMResponse{
		toolCall("c1", "GET", "/api/account", "{}"),
		toolCall("c2", "GET", "/api/positions", "{}"),
		textReply("Account looks healthy and no open positions."),
	}}
	a := New(port, "tok", "test-user", mockGetLLM(llm), testPrompt)

	reply := a.Run("show me account status", nil)

	if llm.calls != 3 {
		t.Fatalf("expected 3 LLM calls (2 tool + 1 final), got %d", llm.calls)
	}
	if reply != "Account looks healthy and no open positions." {
		t.Fatalf("unexpected final reply: %q", reply)
	}
}

// TestAgentAPIResultInContext：工具结果必须作为 tool 消息出现在下一次 LLM 调用中。
func TestAgentAPIResultInContext(t *testing.T) {
	srv, port := mockAPIServer(map[string]string{
		"/api/account": `{"balance":1234.56}`,
	})
	defer srv.Close()

	llm := &mockLLM{responses: []*mcp.LLMResponse{
		toolCall("c1", "GET", "/api/account", "{}"),
		textReply("Balance is 1234.56 USDT."),
	}}
	a := New(port, "tok", "test-user", mockGetLLM(llm), testPrompt)
	a.Run("show balance", nil)

	// 最后一次请求必须包含带余额数据的工具结果消息。
	found := false
	for _, msg := range llm.lastMsgs {
		if msg.Role == "tool" && strings.Contains(msg.Content, "balance") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("tool result message not found in subsequent LLM context; messages: %+v", llm.lastMsgs)
	}
}

// ── 无旁白架构测试 ─────────────────────────────────────

// TestNarrationStructurallyImpossible：当响应中存在 ToolCalls 时，
// 任何 Content 字段都会被忽略，绝不会展示给用户。
// 真实 LLM API 中 ToolCalls 同时出现的 Content 总为空，但我们验证
// 代理会防御性地处理格式异常的响应。
func TestNarrationStructurallyImpossible(t *testing.T) {
	srv, port := mockAPIServer(map[string]string{
		"/api/strategies": `[{"id":"s1","name":"BTC Trend"}]`,
	})
	defer srv.Close()

	// 模拟同时包含 Content 和 ToolCalls 的（异常）响应。
	malformed := &mcp.LLMResponse{
		Content: "Now I will look up your strategies.", // 旁白 —— 绝不能到达用户
		ToolCalls: []mcp.ToolCall{{
			ID:   "c1",
			Type: "function",
			Function: mcp.ToolCallFunction{
				Name:      "api_request",
				Arguments: `{"method":"GET","path":"/api/strategies","body":{}}`,
			},
		}},
	}

	llm := &mockLLM{responses: []*mcp.LLMResponse{
		malformed,
		textReply("You have 1 strategy: BTC Trend."),
	}}
	a := New(port, "tok", "test-user", mockGetLLM(llm), testPrompt)
	reply := a.Run("look up my strategies", nil)

	if strings.Contains(reply, "Now I will") {
		t.Fatalf("narration leaked into final reply: %q", reply)
	}
	if reply != "You have 1 strategy: BTC Trend." {
		t.Fatalf("unexpected reply: %q", reply)
	}
}

// TestOnChunkCalledWithFinalReply：onChunk 接收完整的最终回复。
func TestOnChunkCalledWithFinalReply(t *testing.T) {
	srv, port := mockAPIServer(map[string]string{
		"/api/account": `{"equity":500}`,
	})
	defer srv.Close()

	llm := &mockLLM{responses: []*mcp.LLMResponse{
		toolCall("c1", "GET", "/api/account", "{}"),
		textReply("Equity: 500 USDT."),
	}}
	a := New(port, "tok", "test-user", mockGetLLM(llm), testPrompt)

	var chunks []string
	reply := a.Run("show equity", func(chunk string) {
		chunks = append(chunks, chunk)
	})

	if reply != "Equity: 500 USDT." {
		t.Fatalf("unexpected reply: %q", reply)
	}
	// 应已收到工具调用的 ⏳，随后收到最终回复。
	if len(chunks) < 2 {
		t.Fatalf("expected at least 2 chunks (⏳ + final), got: %v", chunks)
	}
	lastChunk := chunks[len(chunks)-1]
	if lastChunk != "Equity: 500 USDT." {
		t.Fatalf("last chunk should be final reply, got: %q", lastChunk)
	}
}

// ── 工作流测试 ─────────────────────────────────────────────────────────

// TestCreateStrategyWorkflow：模拟创建 BTC 趋势策略。
// 验证：POST 创建策略 → GET 验证 → 最终回复显示策略信息。
func TestCreateStrategyWorkflow(t *testing.T) {
	srv, port := mockAPIServer(map[string]string{
		"POST /api/strategies":   `{"id":"s1","name":"BTC Trend"}`,
		"GET /api/strategies/s1": `{"id":"s1","name":"BTC Trend","config":{"coin_source":{"source_type":"static","static_coins":["BTC/USDT"]},"leverage":5}}`,
	})
	defer srv.Close()

	llm := &mockLLM{responses: []*mcp.LLMResponse{
		toolCall("c1", "POST", "/api/strategies", `{"name":"BTC Trend","config":{}}`),
		toolCall("c2", "GET", "/api/strategies/s1", "{}"),
		textReply("Strategy created: BTC Trend, coin BTC/USDT, leverage 5x."),
	}}
	a := New(port, "tok", "test-user", mockGetLLM(llm), testPrompt)
	reply := a.Run("set up a BTC trend trading strategy for me", nil)

	if llm.calls != 3 {
		t.Fatalf("expected 3 LLM calls, got %d", llm.calls)
	}
	if reply == "" {
		t.Fatalf("empty final reply")
	}
}

// TestFullSetupWorkflow：创建策略 → 验证 → 创建交易员 → 启动交易员。
// 这是 "创建策略并启动" 的工作流。
func TestFullSetupWorkflow(t *testing.T) {
	calls := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.Path
		calls[key]++
		switch key {
		case "POST /api/strategies":
			w.Write([]byte(`{"id":"s1","name":"BTC Trend"}`)) //nolint:errcheck
		case "GET /api/strategies/s1":
			w.Write([]byte(`{"id":"s1","name":"BTC Trend","config":{}}`)) //nolint:errcheck
		case "POST /api/traders":
			w.Write([]byte(`{"id":"tr1","name":"BTC Trend Trader"}`)) //nolint:errcheck
		case "POST /api/traders/tr1/start":
			w.Write([]byte(`{"ok":true}`)) //nolint:errcheck
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	var port int
	fmt.Sscanf(srv.Listener.Addr().String(), "127.0.0.1:%d", &port)

	llm := &mockLLM{responses: []*mcp.LLMResponse{
		toolCall("c1", "POST", "/api/strategies", `{"name":"BTC Trend"}`),
		toolCall("c2", "GET", "/api/strategies/s1", "{}"),
		toolCall("c3", "POST", "/api/traders", `{"name":"BTC Trend Trader","strategy_id":"s1"}`),
		toolCall("c4", "POST", "/api/traders/tr1/start", "{}"),
		textReply("Strategy and trader created and started! BTC Trend Trader is running."),
	}}
	a := New(port, "tok", "test-user", mockGetLLM(llm), testPrompt)
	reply := a.Run("set up a BTC trend trading strategy and start it", nil)

	if llm.calls != 5 {
		t.Fatalf("expected 5 LLM calls, got %d", llm.calls)
	}
	if calls["POST /api/strategies"] != 1 {
		t.Errorf("expected 1 POST /api/strategies, got %d", calls["POST /api/strategies"])
	}
	if calls["POST /api/traders"] != 1 {
		t.Errorf("expected 1 POST /api/traders, got %d", calls["POST /api/traders"])
	}
	if calls["POST /api/traders/tr1/start"] != 1 {
		t.Errorf("expected 1 POST /api/traders/tr1/start, got %d", calls["POST /api/traders/tr1/start"])
	}
	if reply == "" {
		t.Fatalf("empty final reply")
	}
}

// TestStartExistingTrader：交易员已存在时直接启动它。
func TestStartExistingTrader(t *testing.T) {
	calls := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.Path
		calls[key]++
		switch key {
		case "GET /api/my-traders":
			w.Write([]byte(`[{"trader_id":"tr1","trader_name":"BTC Trader","is_running":false}]`)) //nolint:errcheck
		case "POST /api/traders/tr1/start":
			w.Write([]byte(`{"ok":true}`)) //nolint:errcheck
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	var port int
	fmt.Sscanf(srv.Listener.Addr().String(), "127.0.0.1:%d", &port)

	llm := &mockLLM{responses: []*mcp.LLMResponse{
		toolCall("c1", "GET", "/api/my-traders", "{}"),
		toolCall("c2", "POST", "/api/traders/tr1/start", "{}"),
		textReply("Trader BTC Trader has been started."),
	}}
	a := New(port, "tok", "test-user", mockGetLLM(llm), testPrompt)
	reply := a.Run("start the trader", nil)

	if calls["POST /api/traders/tr1/start"] != 1 {
		t.Errorf("expected trader to be started, got %d start calls", calls["POST /api/traders/tr1/start"])
	}
	if reply != "Trader BTC Trader has been started." {
		t.Fatalf("unexpected reply: %q", reply)
	}
}

// ── 安全上限 ───────────────────────────────────────────────────────────

// TestMaxIterations：代理在达到 maxIterations 后终止并返回回退消息。
func TestMaxIterations(t *testing.T) {
	srv, port := mockAPIServer(map[string]string{
		"/api/account": `{"ok":true}`,
	})
	defer srv.Close()

	// 始终返回另一次工具调用 —— 应触发最大迭代次数。
	responses := make([]*mcp.LLMResponse, maxIterations+2)
	for i := range responses {
		responses[i] = toolCall(fmt.Sprintf("c%d", i), "GET", "/api/account", "{}")
	}

	llm := &mockLLM{responses: responses}
	a := New(port, "tok", "test-user", mockGetLLM(llm), testPrompt)
	reply := a.Run("loop forever", nil)

	if reply == "" {
		t.Fatalf("expected a fallback reply, got empty string")
	}
	// 代理总共应恰好发起 maxIterations 次带工具调用的 LLM 请求。
	if llm.calls != maxIterations {
		t.Fatalf("expected %d LLM calls (max iterations), got %d", maxIterations, llm.calls)
	}
}

// TestToolCallIDPropagated：工具结果消息携带正确的 ToolCallID。
func TestToolCallIDPropagated(t *testing.T) {
	srv, port := mockAPIServer(map[string]string{
		"/api/account": `{"balance":999}`,
	})
	defer srv.Close()

	llm := &mockLLM{responses: []*mcp.LLMResponse{
		toolCall("call-xyz-123", "GET", "/api/account", "{}"),
		textReply("Balance is 999."),
	}}
	a := New(port, "tok", "test-user", mockGetLLM(llm), testPrompt)
	a.Run("check balance", nil)

	// 查找工具结果消息并验证 ToolCallID 匹配。
	found := false
	for _, msg := range llm.lastMsgs {
		if msg.Role == "tool" && msg.ToolCallID == "call-xyz-123" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("tool result with ToolCallID='call-xyz-123' not found in messages: %+v", llm.lastMsgs)
	}
}
