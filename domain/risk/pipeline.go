// Package risk 在调用方提供的快照上执行确定性规则，不访问交易所、数据库或系统时钟。
package risk

import "fmt"

type RuleID string
type Verdict string

const (
	Pass        Verdict = "pass"
	Adjust      Verdict = "adjust"
	Warn        Verdict = "warn"
	Reject      Verdict = "reject"
	Unavailable Verdict = "unavailable"
)

// Check 可直接写入决策审计。变化前后数值仅用于调整型规则。
type Check struct {
	ID      RuleID  `json:"id"`
	Verdict Verdict `json:"verdict"`
	Message string  `json:"message,omitempty"`
	Before  float64 `json:"before,omitempty"`
	After   float64 `json:"after,omitempty"`
}

type Trace []Check

func (t Trace) Rejection() string {
	if len(t) > 0 {
		last := t[len(t)-1]
		if last.Verdict == Reject || last.Verdict == Unavailable {
			return last.Message
		}
	}
	return ""
}

// Rule 对输入的副本做一次判断。ID 是持久化和诊断使用的稳定标识。
type Rule[T any] struct {
	ID       RuleID
	Evaluate func(*T) Check
}

type Pipeline[T any] []Rule[T]

// Run 按顺序检查值快照。只有 Adjust 可提交变更；失败时不返回可执行对象。
// T 中的切片和引用由调用方保持只读。
func (rules Pipeline[T]) Run(input T) (T, Trace, error) {
	var zero T
	if len(rules) == 0 {
		return zero, Trace{{ID: "pipeline", Verdict: Unavailable, Message: "风控规则为空"}}, fmt.Errorf("风控规则为空")
	}
	trace := make(Trace, 0, len(rules))
	for _, rule := range rules {
		next := input
		var c Check
		if rule.ID != "" && rule.Evaluate != nil {
			c = rule.Evaluate(&next)
		}
		c.ID = rule.ID
		switch c.Verdict {
		case Pass, Warn:
		case Adjust:
			input = next
		case Reject, Unavailable:
			if c.Message == "" {
				c.Message = fmt.Sprintf("风控规则 %s 未通过", rule.ID)
			}
		default:
			c.Verdict = Unavailable
			c.Message = fmt.Sprintf("风控规则 %s 无有效结果", rule.ID)
		}
		trace = append(trace, c)
		if c.Verdict == Reject || c.Verdict == Unavailable {
			return zero, trace, fmt.Errorf("%s", c.Message)
		}
	}
	return input, trace, nil
}

func pass() Check { return Check{Verdict: Pass} }
func reject(format string, args ...any) Check {
	return Check{Verdict: Reject, Message: fmt.Sprintf(format, args...)}
}

func unavailable(message string) Check { return Check{Verdict: Unavailable, Message: message} }
func warning(message string) Check     { return Check{Verdict: Warn, Message: message} }
func adjusted(before, after float64, message string) Check {
	return Check{Verdict: Adjust, Before: before, After: after, Message: message}
}
