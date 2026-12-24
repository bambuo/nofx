package mcp

import (
	"strings"
	"testing"
)

func TestEstimateMessageTokens(t *testing.T) {
	msgs := []map[string]string{
		{"role": "system", "content": "You are a helpful assistant."},
		{"role": "user", "content": "Hello, how are you?"},
	}
	tokens := estimateMessageTokens(msgs)
	if tokens <= 0 {
		t.Errorf("expected positive token count, got %d", tokens)
	}
	// "You are a helpful assistant." = 28 字符 / 3 + 10 = 约 19
	// "Hello, how are you?" = 19 字符 / 3 + 10 = 约 16
	// 总计约 35
	if tokens < 20 || tokens > 60 {
		t.Errorf("expected ~35 tokens, got %d", tokens)
	}
}

func TestTruncateMessages_NoTruncationNeeded(t *testing.T) {
	msgs := []map[string]string{
		{"role": "system", "content": "Be helpful."},
		{"role": "user", "content": "Hi"},
	}
	result, removed := truncateMessages(msgs, 131072, 2000)
	if removed != 0 {
		t.Errorf("expected no truncation, got %d removed", removed)
	}
	if len(result) != 2 {
		t.Errorf("expected 2 messages, got %d", len(result))
	}
}

func TestTruncateMessages_NoLimit(t *testing.T) {
	msgs := []map[string]string{
		{"role": "user", "content": strings.Repeat("x", 1000000)},
	}
	result, removed := truncateMessages(msgs, 0, 2000)
	if removed != 0 {
		t.Errorf("expected no truncation when maxContext=0, got %d removed", removed)
	}
	if len(result) != 1 {
		t.Errorf("expected 1 message, got %d", len(result))
	}
}

func TestTruncateMessages_TruncatesOldest(t *testing.T) {
	// 创建肯定超过小上下文上限的消息
	msgs := []map[string]string{
		{"role": "system", "content": "System prompt"},
		{"role": "user", "content": strings.Repeat("old message ", 500)},      // 约 2000 字符
		{"role": "assistant", "content": strings.Repeat("old reply ", 500)},   // 约 2000 字符
		{"role": "user", "content": strings.Repeat("newer msg ", 500)},        // 约 2000 字符
		{"role": "assistant", "content": strings.Repeat("newer reply ", 500)}, // 约 2000 字符
		{"role": "user", "content": "latest question"},
	}

	// 设置强制截断的小上下文上限
	result, removed := truncateMessages(msgs, 2000, 500)
	if removed == 0 {
		t.Fatal("expected some messages to be truncated")
	}

	// 系统消息应始终保留
	if result[0]["role"] != "system" {
		t.Error("system message should be first")
	}

	// 最后一条消息应为最新用户消息
	last := result[len(result)-1]
	if last["content"] != "latest question" {
		t.Errorf("last message should be 'latest question', got '%s'", last["content"])
	}

	// 消息数应少于原始数量
	if len(result) >= len(msgs) {
		t.Errorf("expected fewer messages after truncation, got %d (original %d)", len(result), len(msgs))
	}
}

func TestTruncateMessages_PreservesSystemMessages(t *testing.T) {
	msgs := []map[string]string{
		{"role": "system", "content": "System 1"},
		{"role": "system", "content": "System 2"},
		{"role": "user", "content": strings.Repeat("long msg ", 1000)},
		{"role": "user", "content": "short"},
	}

	result, _ := truncateMessages(msgs, 500, 100)

	// 统计系统消息 —— 应全部保留
	systemCount := 0
	for _, msg := range result {
		if msg["role"] == "system" {
			systemCount++
		}
	}
	if systemCount != 2 {
		t.Errorf("expected 2 system messages preserved, got %d", systemCount)
	}
}

func TestTruncateMessages_KeepsAtLeastOneNonSystem(t *testing.T) {
	msgs := []map[string]string{
		{"role": "system", "content": "System"},
		{"role": "user", "content": strings.Repeat("very long ", 10000)},
	}

	result, _ := truncateMessages(msgs, 100, 50)

	nonSystem := 0
	for _, msg := range result {
		if msg["role"] != "system" {
			nonSystem++
		}
	}
	if nonSystem < 1 {
		t.Error("should keep at least 1 non-system message")
	}
}
