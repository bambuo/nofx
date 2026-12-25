package assistant

import (
	"encoding/json"

	"nofx/domain/risk"
	"nofx/store"
)

// RiskEvent 只传递已执行规则的结构化结果，不向模型发送决策原文或提示词。
type RiskEvent struct {
	Cycle  int        `json:"cycle"`
	Stage  string     `json:"stage"`
	Symbol string     `json:"symbol"`
	Action string     `json:"action"`
	Check  risk.Check `json:"check"`
}

func recentRiskEvents(records []*store.DecisionRecord) []RiskEvent {
	const limit = 12
	var events []RiskEvent
	for i := len(records) - 1; i >= 0 && len(events) < limit; i-- {
		record := records[i]
		appendChecks := func(stage, symbol, action string, checks risk.Trace) {
			for _, check := range checks {
				if len(events) >= limit {
					return
				}
				switch check.Verdict {
				case risk.Adjust, risk.Warn, risk.Reject, risk.Unavailable:
					events = append(events, RiskEvent{record.CycleNumber, stage, symbol, action, check})
				}
			}
		}
		var decisions []struct {
			Symbol    string     `json:"symbol"`
			Action    string     `json:"action"`
			Preflight risk.Trace `json:"preflight"`
		}
		if json.Unmarshal([]byte(record.DecisionJSON), &decisions) == nil {
			for _, d := range decisions {
				appendChecks("preflight", d.Symbol, d.Action, d.Preflight)
			}
		}
		for _, d := range record.Decisions {
			appendChecks("execution", d.Symbol, d.Action, d.RiskChecks)
		}
	}
	return events
}
