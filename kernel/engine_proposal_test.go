package kernel

import (
	"testing"

	tradingdomain "nofx/domain/trading"
)

func TestDecisionBoundaryBuildsTypedProposals(t *testing.T) {
	decisions := []Decision{
		{Symbol: "SOLUSDT", Action: "open_long", Leverage: 20, PositionSizeUSD: 100, StopLoss: 50, TakeProfit: 200, Confidence: 80, Reasoning: "trend"},
		{Symbol: "ETHUSDT", Action: "close_short", Confidence: 70, Reasoning: "exit"},
		{Symbol: "", Action: "wait", Reasoning: "no setup"},
	}
	proposals, err := buildDecisionProposals(decisions, 100, preflightRiskPolicy(10, 5, 10, 1.5))
	if err != nil {
		t.Fatalf("buildDecisionProposals: %v", err)
	}
	if len(proposals) != 3 {
		t.Fatalf("proposal count = %d", len(proposals))
	}
	open, ok := proposals[0].(tradingdomain.OpenPosition)
	if !ok {
		t.Fatalf("proposal[0] type = %T, want OpenPosition", proposals[0])
	}
	if open.Action() != tradingdomain.ActionOpenLong || open.Leverage() != 5 || decisions[0].Leverage != 5 {
		t.Fatalf("open proposal/leverage = %#v / %d", open, decisions[0].Leverage)
	}
	if _, ok := proposals[1].(tradingdomain.ClosePosition); !ok || proposals[1].Action() != tradingdomain.ActionCloseShort {
		t.Fatalf("proposal[1] = %T %s", proposals[1], proposals[1].Action())
	}
	hold, ok := proposals[2].(tradingdomain.Hold)
	if !ok || hold.Action() != tradingdomain.ActionWait || hold.Symbol() != "ALL" || decisions[2].Symbol != "ALL" {
		t.Fatalf("proposal[2] = %#v, wire symbol = %q", proposals[2], decisions[2].Symbol)
	}
}
