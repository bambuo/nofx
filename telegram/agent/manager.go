package agent

import (
	"nofx/logger"
	"nofx/mcp"
	"sync"
	"time"
)

// Manager 为每个 Telegram chat ID 保存一个 Agent。
// 同一聊天的消息按顺序处理（OpenClaw Lane Queue 模式）。
type Manager struct {
	mu           sync.Mutex
	agents       map[int64]*Agent
	lanes        map[int64]chan struct{}
	apiPort      int
	botToken     string
	userID       string
	getLLM       func() mcp.AIClient
	systemPrompt string
}

// NewManager 创建 Manager。此前调用 api.GetAPIDocs()，并将其结果作为 apiDocs 传入。
// userEmail 是用户询问 "who am I" 时显示的注册邮箱。
// userID 是用于 API 身份验证的内部数据库 UUID。
func NewManager(apiPort int, botToken, userEmail, userID string, getLLM func() mcp.AIClient, apiDocs string) *Manager {
	return &Manager{
		agents:       make(map[int64]*Agent),
		lanes:        make(map[int64]chan struct{}),
		apiPort:      apiPort,
		botToken:     botToken,
		userID:       userID,
		getLLM:       getLLM,
		systemPrompt: BuildAgentPrompt(apiDocs, userEmail, userID),
	}
}

// Run 处理指定 chat ID 的消息。
// 如果同一聊天正在处理消息，此调用会阻塞直到处理完成
// 或等待通道超时（60 秒），以先发生者为准。
// onChunk 可选 —— 设置后会逐步转发 LLM 回复分块（SSE 流式传输）。
func (m *Manager) Run(chatID int64, userMessage string, onChunk func(string)) string {
	a, lane := m.getOrCreate(chatID)
	select {
	case lane <- struct{}{}:
	case <-time.After(60 * time.Second):
		logger.Warnf("Agent: lane wait timeout for chat %d — previous message still processing", chatID)
		return "Previous message is still being processed. Please wait a moment and try again."
	}
	defer func() { <-lane }()
	return a.Run(userMessage, onChunk)
}

// Reset 清空指定聊天的记忆（在 /start 时调用）。
func (m *Manager) Reset(chatID int64) {
	m.mu.Lock()
	a, ok := m.agents[chatID]
	m.mu.Unlock()
	if ok {
		a.ResetMemory()
	}
}

func (m *Manager) getOrCreate(chatID int64) (*Agent, chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()

	a, ok := m.agents[chatID]
	if !ok {
		a = New(m.apiPort, m.botToken, m.userID, m.getLLM, m.systemPrompt)
		m.agents[chatID] = a
	}
	lane, ok := m.lanes[chatID]
	if !ok {
		lane = make(chan struct{}, 1) // 二元信号量：每个聊天同一时间只处理一条消息
		m.lanes[chatID] = lane
	}
	return a, lane
}
