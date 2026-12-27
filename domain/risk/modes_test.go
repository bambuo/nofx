package risk

import (
	"slices"
	"testing"

	"github.com/shopspring/decimal"

	"nofx/domain/trading"
)

func TestOpenRuleModes(t *testing.T) {
	open := sample(t)
	base := Limits{MinConfidence: 80, MaxMarginUsage: .9}
	ctx := ExecutionContext{EquityUSD: dec(100), AvailableBalance: dec(100), MarginUsed: dec(80), MarginUsedKnown: true, ReferencePrice: dec(100)}
	for _, tc := range []struct {
		name      string
		configure func(*Limits)
		snapshot  func(*ExecutionContext)
		id        RuleID
		want      Verdict
	}{
		{"observation ratio", nil, nil, "market_risk_reward", Warn},
		{"observation margin", nil, nil, MarginUsage, Warn},
		{"enforced market ratio", func(l *Limits) { l.EnforceMarketRiskReward = true }, nil, "market_risk_reward", Reject},
		{"enforced margin", func(l *Limits) { l.EnforceMaxMarginUsage = true }, nil, MarginUsage, Reject},
		{"enforced confidence", func(l *Limits) { l.EnforceMinConfidence = true }, nil, Confidence, Reject},
		{"missing live quote", func(l *Limits) { l.EnforceMarketRiskReward = true }, func(c *ExecutionContext) { c.ReferencePrice = decimal.Zero }, "market_risk_reward", Unavailable},
		{"zero margin without a reliable snapshot", func(l *Limits) { l.EnforceMaxMarginUsage = true }, func(c *ExecutionContext) { c.MarginUsed, c.MarginUsedKnown = decimal.Zero, false }, MarginUsage, Unavailable},
		{"known zero margin", func(l *Limits) { l.EnforceMaxMarginUsage = true }, func(c *ExecutionContext) { c.MarginUsed = decimal.Zero }, MarginUsage, Pass},
		{"margin exactly at limit", func(l *Limits) { l.EnforceMaxMarginUsage = true }, func(c *ExecutionContext) { c.MarginUsed = dec(70) }, MarginUsage, Pass},
		{"ratio above limit", func(l *Limits) { l.EnforceMarketRiskReward = true }, func(c *ExecutionContext) { c.ReferencePrice = dec(96) }, "market_risk_reward", Pass},
	} {
		t.Run(tc.name, func(t *testing.T) {
			limits, snapshot := base, ctx
			if tc.configure != nil {
				tc.configure(&limits)
			}
			if tc.snapshot != nil {
				tc.snapshot(&snapshot)
			}
			review, err := NewPolicy(limits).ReviewOpenForExecution(open, snapshot)
			blocked := tc.want == Reject || tc.want == Unavailable
			if blocked != (err != nil) || !slices.ContainsFunc(review.Trace, func(c Check) bool { return c.ID == tc.id && c.Verdict == tc.want }) {
				t.Fatalf("want %s from %s, got %v (%v)", tc.want, tc.id, review.Trace, err)
			}
		})
	}
}

func TestLiveRewardThresholdIsIndependentFromLegacyEstimate(t *testing.T) {
	policy := NewPolicy(Limits{EnforceMarketRiskReward: true, MinRiskRewardRatio: 5})
	open := mustOpen(t, trading.OpenPositionInput{Symbol: "SOLUSDT", Side: trading.PositionLong, Leverage: 3, NotionalUSD: 60, StopLoss: 90, TakeProfit: 150})
	if _, err := policy.PreflightOpen(open, dec(100), AssetAltcoin); err != nil {
		t.Fatal(err)
	}
	if _, err := policy.ReviewOpenForExecution(open, ExecutionContext{EquityUSD: dec(100), AvailableBalance: dec(100), ReferencePrice: dec(100)}); err != nil {
		t.Fatal(err)
	}
}
