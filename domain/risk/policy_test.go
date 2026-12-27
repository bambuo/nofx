package risk

import (
	"strings"
	"testing"

	"nofx/domain/trading"
)

func mustOpen(t *testing.T, in trading.OpenPositionInput) trading.OpenPosition {
	t.Helper()
	open, err := trading.NewOpenPosition(in)
	if err != nil {
		t.Fatal(err)
	}
	return open
}

func TestPreflightRiskMatchesEstablishedPolicy(t *testing.T) {
	policy := NewPolicy(Limits{
		MajorMaxLeverage: 10, AltcoinMaxLeverage: 5,
		MajorMaxPositionValueRatio: 10, AltcoinMaxPositionValueRatio: 1.5,
		MinRiskRewardRatio: 3,
	})
	open := mustOpen(t, trading.OpenPositionInput{
		Symbol: "SOLUSDT", Side: trading.PositionLong, Leverage: 20, NotionalUSD: 100,
		StopLoss: 50, TakeProfit: 200,
	})
	review, err := policy.PreflightOpen(open, dec(100), AssetAltcoin)
	if err != nil {
		t.Fatalf("PreflightOpen: %v", err)
	}
	if review.Proposal.Leverage() != 5 {
		t.Fatalf("leverage = %d, want 5", review.Proposal.Leverage())
	}
	if len(review.Adjustments) != 1 || review.Adjustments[0].ID != MaxLeverage {
		t.Fatalf("adjustments = %#v", review.Adjustments)
	}

	oversized := mustOpen(t, trading.OpenPositionInput{
		Symbol: "SOLUSDT", Side: trading.PositionLong, Leverage: 5, NotionalUSD: 151.51,
		StopLoss: 50, TakeProfit: 200,
	})
	if _, err := policy.PreflightOpen(oversized, dec(100), AssetAltcoin); err == nil || !strings.Contains(err.Error(), "cannot exceed") {
		t.Fatalf("oversized err = %v", err)
	}

	xyz := mustOpen(t, trading.OpenPositionInput{
		Symbol: "xyz:SP500", Side: trading.PositionLong, Leverage: 10, NotionalUSD: 306.8,
		StopLoss: 95, TakeProfit: 120,
	})
	if _, err := policy.PreflightOpen(xyz, dec(30.68), ClassifyAsset(xyz.Symbol(), true)); err != nil {
		t.Fatalf("XYZ full notional should pass: %v", err)
	}

	lowRR := mustOpen(t, trading.OpenPositionInput{
		Symbol: "SOLUSDT", Side: trading.PositionLong, Leverage: 5, NotionalUSD: 100,
		StopLoss: 99, TakeProfit: 100.5,
	})
	strictRR := NewPolicy(Limits{MinRiskRewardRatio: 5})
	if _, err := strictRR.PreflightOpen(lowRR, dec(100), AssetAltcoin); err == nil || !strings.Contains(err.Error(), "risk/reward") {
		t.Fatalf("low RR err = %v", err)
	}
}

func TestExecutionRiskCapsFreshAccountAndMargin(t *testing.T) {
	policy := NewPolicy(Limits{
		MaxPositions: 3, MajorMaxLeverage: 10, AltcoinMaxLeverage: 5,
		MajorMaxPositionValueRatio: 5, AltcoinMaxPositionValueRatio: 1,
		MinPositionSizeUSD: 12,
	})
	open := mustOpen(t, trading.OpenPositionInput{
		Symbol: "SOLUSDT", Side: trading.PositionShort, Leverage: 5, NotionalUSD: 180,
		StopLoss: 120, TakeProfit: 50,
	})
	review, err := policy.ReviewOpenForExecution(open, ExecutionContext{
		AssetClass: AssetAltcoin, EquityUSD: dec(100), AvailableBalance: dec(10), OpenPositions: 1,
	})
	if err != nil {
		t.Fatalf("ReviewOpenForExecution: %v", err)
	}
	capped := review.Proposal.Notional()
	if !capped.LessThan(dec(180)) || !capped.IsPositive() {
		t.Fatalf("notional was not capped: %s", capped)
	}
	if review.Proposal.Leverage() != 5 || len(review.Adjustments) != 2 {
		t.Fatalf("review = %#v", review)
	}
	if _, err := policy.ReviewOpenForExecution(open, ExecutionContext{
		AssetClass: AssetAltcoin, EquityUSD: dec(100), AvailableBalance: dec(100), OpenPositions: 3,
	}); err == nil || !strings.Contains(err.Error(), "max positions") {
		t.Fatalf("max positions err = %v", err)
	}
}
