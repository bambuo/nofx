package session

import (
	"fmt"
	"nofx/mcp"
	"strings"
)

const (
	compactionThresholdTokens = 3000
	charsPerToken             = 3 // 用于 token 计数的粗略估算
)

type Message struct {
	Role    string // "user" 或 "assistant"
	Content string
}

// Memory 管理对话历史并自动压缩。
// 灵感来自 openclaw 的压缩模式：
// 当 ShortTerm 超过阈值时，LLM 静默将其摘要到 LongTerm。
type Memory struct {
	LongTerm  string    // 持久摘要（经过压缩仍保留，用户不会察觉此过程）
	ShortTerm []Message // 近期对话（压缩时清空）
	llm       mcp.AIClient
}

func NewMemory(llm mcp.AIClient) *Memory {
	return &Memory{llm: llm}
}

// Add 追加一条消息，超过阈值时触发压缩
func (m *Memory) Add(role, content string) {
	m.ShortTerm = append(m.ShortTerm, Message{Role: role, Content: content})
	if m.estimateTokens() > compactionThresholdTokens {
		m.compact()
	}
}

// BuildContext 返回代理对话历史的上下文字符串。
func (m *Memory) BuildContext() string {
	var sb strings.Builder
	if m.LongTerm != "" {
		sb.WriteString("[Summary of earlier conversation]\n")
		sb.WriteString(m.LongTerm)
		sb.WriteString("\n\n")
	}
	if len(m.ShortTerm) > 0 {
		sb.WriteString("[Recent conversation]\n")
		for _, msg := range m.ShortTerm {
			sb.WriteString(fmt.Sprintf("%s: %s\n", msg.Role, msg.Content))
		}
	}
	return sb.String()
}

// Reset 清空短期历史（故意保留 LongTerm）
func (m *Memory) Reset() {
	m.ShortTerm = []Message{}
}

// ResetFull 清空包括长期记忆在内的所有内容
func (m *Memory) ResetFull() {
	m.ShortTerm = []Message{}
	m.LongTerm = ""
}

func (m *Memory) estimateTokens() int {
	total := len(m.LongTerm)
	for _, msg := range m.ShortTerm {
		total += len(msg.Content)
	}
	return total / charsPerToken
}

// compact 将短期历史摘要到长期记忆。
// 此过程静默运行 —— 用户不会看到。
// 如果 LLM 调用失败，短期历史原样保留（不丢失数据）。
func (m *Memory) compact() {
	if m.llm == nil || len(m.ShortTerm) == 0 {
		return
	}
	history := m.BuildContext()
	systemPrompt := `You are a conversation summarizer. Compress the following trading assistant conversation into a concise summary.

Must preserve:
- What the user is configuring (strategy/exchange/model/trader)
- Confirmed parameters (trading pairs, leverage, stop loss, indicators, etc.)
- Pending or missing parameters
- User preferences and requirements

Output: plain text summary, under 200 words.`

	summary, err := m.llm.CallWithMessages(systemPrompt, history)
	if err != nil {
		// 压缩失败：原样保留短期历史，绝不丢失用户数据
		return
	}
	if m.LongTerm != "" {
		m.LongTerm = m.LongTerm + "\n" + summary
	} else {
		m.LongTerm = summary
	}
	m.ShortTerm = []Message{}
}
