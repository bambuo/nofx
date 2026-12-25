package trading

import "testing"

func mustOpen(t *testing.T, in OpenPositionInput) OpenPosition {
	t.Helper()
	p, err := NewOpenPosition(in)
	if err != nil {
		t.Fatalf("NewOpenPosition: %v", err)
	}
	return p
}

func TestProposalConstructorsEncodeActionSpecificFields(t *testing.T) {
	open := mustOpen(t, OpenPositionInput{
		Symbol: "SOLUSDT", Side: PositionLong, Leverage: 5, NotionalUSD: 100,
		StopLoss: 50, TakeProfit: 200, Confidence: 80, Reasoning: "trend",
	})
	if open.Action() != ActionOpenLong || open.Side() != PositionLong || open.Leverage() != 5 {
		t.Fatalf("unexpected open proposal: %#v", open)
	}
	closeShort, err := NewClosePosition(ClosePositionInput{Symbol: "BTCUSDT", Side: PositionShort, Confidence: 70, Reasoning: "exit"})
	if err != nil {
		t.Fatalf("NewClosePosition: %v", err)
	}
	if closeShort.Action() != ActionCloseShort {
		t.Fatalf("action = %q", closeShort.Action())
	}

	bad := []OpenPositionInput{
		{Symbol: "", Side: PositionLong, Leverage: 2, NotionalUSD: 100, StopLoss: 90, TakeProfit: 120},
		{Symbol: "BTCUSDT", Side: PositionLong, Leverage: 0, NotionalUSD: 100, StopLoss: 90, TakeProfit: 120},
		{Symbol: "BTCUSDT", Side: PositionLong, Leverage: 2, NotionalUSD: 100, StopLoss: 120, TakeProfit: 90},
		{Symbol: "BTCUSDT", Side: PositionShort, Leverage: 2, NotionalUSD: 100, StopLoss: 90, TakeProfit: 120},
	}
	for _, in := range bad {
		if _, err := NewOpenPosition(in); err == nil {
			t.Fatalf("expected invalid open input to fail: %#v", in)
		}
	}
}

func TestSortProposalsClosesBeforeOpensAndNoOps(t *testing.T) {
	open := mustOpen(t, OpenPositionInput{
		Symbol: "BTCUSDT", Side: PositionLong, Leverage: 2, NotionalUSD: 100,
		StopLoss: 90, TakeProfit: 120,
	})
	closeShort, _ := NewClosePosition(ClosePositionInput{Symbol: "ETHUSDT", Side: PositionShort})
	hold, _ := NewHold(HoldInput{Symbol: "ALL"})
	got := SortProposals([]Proposal{hold, open, closeShort})
	want := []Action{ActionCloseShort, ActionOpenLong, ActionHold}
	for i := range want {
		if got[i].Action() != want[i] {
			t.Fatalf("position %d action = %s, want %s", i, got[i].Action(), want[i])
		}
	}
}
