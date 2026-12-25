package assistant

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"nofx/domain/risk"
	"nofx/store"

	"google.golang.org/adk/v2/agent"
)

type riskUser struct {
	agent.Context
	id string
}

func (u riskUser) UserID() string { return u.id }

func TestInspectRiskAuditOwnershipAndRedaction(t *testing.T) {
	svc, st := newTestService(t)
	record := &store.DecisionRecord{
		TraderID: "trader-1", CycleNumber: 42, RawResponse: "PRIVATE_RAW",
		DecisionJSON: `[{"symbol":"BTC","action":"open_long","reasoning":"PRIVATE_REASON","preflight":[{"id":"max_leverage","verdict":"adjust","before":20,"after":5}]}]`,
		Decisions: []store.DecisionAction{{Symbol: "BTC", Action: "open_long", Reasoning: "PRIVATE_ACTION", RiskChecks: risk.Trace{
			{ID: "equity", Verdict: risk.Pass}, {ID: risk.MaxPositions, Verdict: risk.Reject, Message: "仓位已满"},
		}}},
	}
	if err := st.Decision().LogDecision(record); err != nil {
		t.Fatal(err)
	}
	args := InspectTraderArgs{TraderID: record.TraderID}
	if _, err := svc.toolInspectTrader(riskUser{id: "user-2"}, args); !errors.Is(err, ErrTraderNotFound) {
		t.Fatalf("越权读取 %v", err)
	}
	got, err := svc.toolInspectTrader(riskUser{id: "user-1"}, args)
	if err != nil {
		t.Fatal(err)
	}
	events := got.RecentRisk
	if len(events) != 2 || events[0].Check.Before != 20 || events[0].Check.After != 5 || events[1].Check.ID != risk.MaxPositions || events[1].Cycle != 42 {
		t.Fatal(events)
	}
	data, err := json.Marshal(got)
	if err != nil || strings.Contains(string(data), "PRIVATE_") {
		t.Fatal("助手结果包含原始决策内容", err)
	}
}
