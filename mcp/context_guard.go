package mcp

import (
	"fmt"
	"unicode/utf8"
)

// estimateMessageTokens 估算聊天消息列表的 token 数。
// 使用约每 token 3 个字符的启发式规则（对中英混合文本偏保守）。
// 每条消息约有 10 token 的角色/格式开销。
func estimateMessageTokens(messages []map[string]string) int {
	total := 0
	for _, msg := range messages {
		content := msg["content"]
		charCount := utf8.RuneCountInString(content)
		total += charCount/3 + 10 // 约每 token 3 个字符 + 开销
	}
	return total
}

// estimateMessageTokensAny 类似 estimateMessageTokens，但用于 map[string]any 消息
// （供需要 tool_calls 支持的 BuildRequestBodyFromRequest 使用）。
func estimateMessageTokensAny(messages []map[string]any) int {
	total := 0
	for _, msg := range messages {
		content := fmt.Sprintf("%v", msg["content"])
		charCount := utf8.RuneCountInString(content)
		total += charCount/3 + 10
	}
	return total
}

// truncateMessages 移除最早的非系统消息，直到估算 token 数
// 符合上下文上限。返回截断后的消息以及移除的
// 消息数量。
//
// Rules:
//   - 从不移除系统消息（role="system"）
//   - 优先移除最早的非系统消息
//   - 保留最近的消息
//   - 无需截断时原样返回消息
func truncateMessages(messages []map[string]string, maxContext, maxTokens int) ([]map[string]string, int) {
	if maxContext <= 0 {
		return messages, 0
	}

	budget := maxContext - maxTokens
	if budget <= 0 {
		budget = maxContext / 2 // 安全：至少为输入保留一半
	}

	estimated := estimateMessageTokens(messages)
	if estimated <= budget {
		return messages, 0
	}

	// 将系统消息（全部保留）与非系统消息（可截断）分开
	var systemMsgs []map[string]string
	var otherMsgs []map[string]string
	for _, msg := range messages {
		if msg["role"] == "system" {
			systemMsgs = append(systemMsgs, msg)
		} else {
			otherMsgs = append(otherMsgs, msg)
		}
	}

	// 计算系统消息 token（不可移除）
	systemTokens := estimateMessageTokens(systemMsgs)
	remainingBudget := budget - systemTokens
	if remainingBudget <= 0 {
		return messages, 0
	}

	// 移除最早的非系统消息直到满足上限
	removed := 0
	for len(otherMsgs) > 1 {
		currentTokens := estimateMessageTokens(otherMsgs)
		if currentTokens <= remainingBudget {
			break
		}
		otherMsgs = otherMsgs[1:]
		removed++
	}

	if removed == 0 {
		return messages, 0
	}

	result := make([]map[string]string, 0, len(systemMsgs)+len(otherMsgs))
	result = append(result, systemMsgs...)
	result = append(result, otherMsgs...)
	return result, removed
}

// truncateMessagesAny 类似 truncateMessages，但用于 map[string]any 消息。
func truncateMessagesAny(messages []map[string]any, maxContext, maxTokens int) ([]map[string]any, int) {
	if maxContext <= 0 {
		return messages, 0
	}

	budget := maxContext - maxTokens
	if budget <= 0 {
		budget = maxContext / 2
	}

	estimated := estimateMessageTokensAny(messages)
	if estimated <= budget {
		return messages, 0
	}

	var systemMsgs []map[string]any
	var otherMsgs []map[string]any
	for _, msg := range messages {
		role, _ := msg["role"].(string)
		if role == "system" {
			systemMsgs = append(systemMsgs, msg)
		} else {
			otherMsgs = append(otherMsgs, msg)
		}
	}

	systemTokens := estimateMessageTokensAny(systemMsgs)
	remainingBudget := budget - systemTokens
	if remainingBudget <= 0 {
		return messages, 0
	}

	removed := 0
	for len(otherMsgs) > 1 {
		currentTokens := estimateMessageTokensAny(otherMsgs)
		if currentTokens <= remainingBudget {
			break
		}
		otherMsgs = otherMsgs[1:]
		removed++
	}

	if removed == 0 {
		return messages, 0
	}

	result := make([]map[string]any, 0, len(systemMsgs)+len(otherMsgs))
	result = append(result, systemMsgs...)
	result = append(result, otherMsgs...)
	return result, removed
}
