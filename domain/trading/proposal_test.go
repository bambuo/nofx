package trading

import (
	"strings"
	"testing"
)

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

func TestPreflightRiskMatchesEstablishedPolicy(t *testing.T) {
	policy := NewRiskPolicy(RiskLimits{
		MajorMaxLeverage: 10, AltcoinMaxLeverage: 5,
		MajorMaxPositionValueRatio: 10, AltcoinMaxPositionValueRatio: 1.5,
		MinRiskRewardRatio: 3,
	})
	open := mustOpen(t, OpenPositionInput{
		Symbol: "SOLUSDT", Side: PositionLong, Leverage: 20, NotionalUSD: 100,
		StopLoss: 50, TakeProfit: 200,
	})
	review, err := policy.PreflightOpen(open, 100, AssetAltcoin)
	if err != nil {
		t.Fatalf("PreflightOpen: %v", err)
	}
	if review.Proposal.Leverage() != 5 {
		t.Fatalf("leverage = %d, want 5", review.Proposal.Leverage())
	}
	if len(review.Adjustments) != 1 || review.Adjustments[0].Code != "leverage_clamped" {
		t.Fatalf("adjustments = %#v", review.Adjustments)
	}

	oversized := mustOpen(t, OpenPositionInput{
		Symbol: "SOLUSDT", Side: PositionLong, Leverage: 5, NotionalUSD: 151.51,
		StopLoss: 50, TakeProfit: 200,
	})
	if _, err := policy.PreflightOpen(oversized, 100, AssetAltcoin); err == nil || !strings.Contains(err.Error(), "cannot exceed") {
		t.Fatalf("oversized err = %v", err)
	}

	xyz := mustOpen(t, OpenPositionInput{
		Symbol: "xyz:SP500", Side: PositionLong, Leverage: 10, NotionalUSD: 306.8,
		StopLoss: 95, TakeProfit: 120,
	})
	if _, err := policy.PreflightOpen(xyz, 30.68, ClassifyAsset(xyz.Symbol(), true)); err != nil {
		t.Fatalf("XYZ full notional should pass: %v", err)
	}

	lowRR := mustOpen(t, OpenPositionInput{
		Symbol: "SOLUSDT", Side: PositionLong, Leverage: 5, NotionalUSD: 100,
		StopLoss: 99, TakeProfit: 100.5,
	})
	strictRR := NewRiskPolicy(RiskLimits{MinRiskRewardRatio: 5})
	if _, err := strictRR.PreflightOpen(lowRR, 100, AssetAltcoin); err == nil || !strings.Contains(err.Error(), "risk/reward") {
		t.Fatalf("low RR err = %v", err)
	}
}

func TestExecutionRiskCapsFreshAccountAndMargin(t *testing.T) {
	policy := NewRiskPolicy(RiskLimits{
		MaxPositions: 3, MajorMaxLeverage: 10, AltcoinMaxLeverage: 5,
		MajorMaxPositionValueRatio: 5, AltcoinMaxPositionValueRatio: 1,
		MinPositionSizeUSD: 12,
	})
	open := mustOpen(t, OpenPositionInput{
		Symbol: "SOLUSDT", Side: PositionShort, Leverage: 5, NotionalUSD: 180,
		StopLoss: 120, TakeProfit: 50,
	})
	review, err := policy.ReviewOpenForExecution(open, ExecutionRiskContext{
		AssetClass: AssetAltcoin, EquityUSD: 100, AvailableBalance: 10, OpenPositions: 1,
	})
	if err != nil {
		t.Fatalf("ReviewOpenForExecution: %v", err)
	}
	if review.Proposal.NotionalUSD() >= 180 || review.Proposal.NotionalUSD() <= 0 {
		t.Fatalf("notional was not capped: %.4f", review.Proposal.NotionalUSD())
	}
	if review.Proposal.Leverage() != 5 || len(review.Adjustments) != 2 {
		t.Fatalf("review = %#v", review)
	}
	if _, err := policy.ReviewOpenForExecution(open, ExecutionRiskContext{
		AssetClass: AssetAltcoin, EquityUSD: 100, AvailableBalance: 100, OpenPositions: 3,
	}); err == nil || !strings.Contains(err.Error(), "max positions") {
		t.Fatalf("max positions err = %v", err)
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
