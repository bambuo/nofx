package risk

import (
	"math"
	"slices"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"nofx/domain/trading"
)

func dec(v float64) decimal.Decimal { return decimal.NewFromFloat(v) }

func TestPipelineCommitsOnlyAdjustmentsAndStopsOnFailure(t *testing.T) {
	rules := Pipeline[int]{
		{"adjust", func(v *int) Check { *v /= 2; return adjusted(10, 5, "缩量") }},
		{"warn", func(v *int) Check { *v = 99; return warning("仅观察") }},
		{"pass", func(v *int) Check {
			if *v != 5 {
				t.Fatal(*v)
			}
			*v = 66
			return pass()
		}},
	}
	value, trace, err := rules.Run(10)
	if err != nil || value != 5 || len(trace) != 3 || trace.Rejection() != "" {
		t.Fatal(value, trace, err)
	}
	for _, c := range []Check{reject("拒绝"), unavailable("无法检查"), {}, {Verdict: "invalid"}} {
		stop := append(slices.Clone(rules), Rule[int]{"stop", func(*int) Check { return c }}, Rule[int]{"unexpected", func(*int) Check { t.Fatal("拒绝后继续执行"); return pass() }})
		value, trace, err = stop.Run(10)
		if err == nil || value != 0 || len(trace) != 4 || trace.Rejection() == "" || trace[3].ID != "stop" {
			t.Fatal(value, trace, err)
		}
	}
	for _, chain := range []Pipeline[int]{nil, {{ID: "missing"}}, {{Evaluate: func(*int) Check { return pass() }}}} {
		if _, _, err := chain.Run(1); err == nil {
			t.Fatal("缺少有效规则时放行")
		}
	}
}

func sample(t *testing.T) trading.OpenPosition {
	t.Helper()
	return mustOpen(t, trading.OpenPositionInput{Symbol: "SOLUSDT", Side: trading.PositionLong, Leverage: 20, NotionalUSD: 200, StopLoss: 90, TakeProfit: 120, Confidence: 60})
}

func TestSizingOrderAndBoundaries(t *testing.T) {
	policy := NewPolicy(Limits{MinConfidence: 80, MaxMarginUsage: .9})
	open := sample(t)
	ctx := ExecutionContext{EquityUSD: dec(100), AvailableBalance: dec(10), MarginUsed: dec(89), ReferencePrice: dec(100)}
	got, err := policy.ReviewOpenForExecution(open, ctx)
	if err != nil {
		t.Fatal(err)
	}
	expected := dec(10).Div(dec(1.01).Div(decimal.NewFromInt(5)).Add(dec(.001))).Mul(dec(.98))
	if got.Proposal.Notional().Sub(expected).Abs().GreaterThan(decimal.RequireFromString("1e-10")) ||
		got.Proposal.Leverage() != 5 || !open.Notional().Equal(dec(200)) || open.Leverage() != 20 {
		t.Fatal(got)
	}
	var changes []RuleID
	for _, c := range got.Adjustments {
		if c.After >= c.Before {
			t.Fatalf("调整增加风险 %+v", c)
		}
		changes = append(changes, c.ID)
	}
	if !slices.Equal(changes, []RuleID{MaxLeverage, MaxPositionValue, AvailableMargin}) {
		t.Fatal(changes)
	}
	for _, id := range []RuleID{MarginUsage, "market_risk_reward"} {
		if !slices.ContainsFunc(got.Trace, func(c Check) bool { return c.ID == id && c.Verdict == Warn }) {
			t.Fatal(got.Trace)
		}
	}
	ctx.AvailableBalance = dec(1)
	refused, err := policy.ReviewOpenForExecution(open, ctx)
	if err == nil || refused.Proposal.Symbol() != "" || refused.Trace[len(refused.Trace)-1].ID != MinPositionSize {
		t.Fatal(refused, err)
	}
	// 1% 容差边界按十进制精确判定：上限为 100 × 1.01 = 101，超过即拒绝。
	for _, tc := range []struct {
		amount  float64
		allowed bool
	}{
		{11.99, false}, {12, true}, {101, true}, {101.01, false},
	} {
		pre, err := policy.PreflightOpen(open.WithSizing(5, dec(tc.amount)), dec(100), AssetAltcoin)
		if (err == nil) != tc.allowed {
			t.Fatal(tc, err)
		}
		if err == nil && pre.Trace[len(pre.Trace)-1].Verdict != Warn {
			t.Fatal("未记录置信度偏差", pre.Trace)
		}
	}
}

func TestInvalidSnapshots(t *testing.T) {
	p := NewPolicy(Limits{})
	open := sample(t)
	for _, bad := range []decimal.Decimal{dec(-1), decimal.Zero} {
		if MarketPrice(bad).Verdict != Unavailable {
			t.Fatal(bad)
		}
		if _, err := p.PreflightOpen(open, bad, AssetAltcoin); err == nil {
			t.Fatal(bad)
		}
		for _, ctx := range []ExecutionContext{{EquityUSD: bad, AvailableBalance: dec(100)}, {EquityUSD: dec(100), AvailableBalance: bad}} {
			if _, err := p.ReviewOpenForExecution(open, ctx); err == nil {
				t.Fatal(ctx)
			}
		}
	}
	if SameSidePosition(open, true).Verdict != Reject || SameSidePosition(open, false).Verdict != Pass {
		t.Fatal("同向持仓判断错误")
	}
}

func TestMarketRewardUsesDirectionAndReference(t *testing.T) {
	short := mustOpen(t, trading.OpenPositionInput{Symbol: "BTC", Side: trading.PositionShort, Leverage: 2, NotionalUSD: 100, StopLoss: 110, TakeProfit: 80})
	for _, open := range []trading.OpenPosition{sample(t), short} {
		rr, _, _ := rewardAt(open, dec(100))
		if !rr.Equal(dec(2)) {
			t.Fatal(rr)
		}
		rr, _, _ = rewardAt(open, open.StopLoss())
		if !rr.IsZero() {
			t.Fatal(rr)
		}
	}
}

func TestThrottleBoundaries(t *testing.T) {
	now := time.Unix(100000, 0)
	for _, tc := range []struct {
		a       Activity
		blocked bool
	}{
		{Activity{Queued: 6}, true}, {Activity{HourlyOpens: 30}, true}, {Activity{HourlyOpens: 29}, false},
		{Activity{LastClose: now.Add(-30 * time.Minute)}, true}, {Activity{LastClose: now.Add(-30*time.Minute - time.Millisecond)}, false},
		{Activity{HistoryUnavailable: true}, false},
	} {
		tc.a.Now = now
		trace := CheckOpenActivity(tc.a)
		if (trace.Rejection() != "") != tc.blocked {
			t.Fatal(tc, trace)
		}
		if tc.a.HistoryUnavailable && trace[2].Verdict != Warn {
			t.Fatal(trace)
		}
	}
	for _, tc := range []struct {
		minutes int
		pnl     float64
		blocked bool
	}{
		{44, 0, true}, {44, -2.5, false}, {44, 5, false}, {45, 0, true}, {45, -1, false}, {89, 2, false}, {90, 0, false},
	} {
		trace := CheckHolding(Holding{Now: now, Entry: now.Add(-time.Duration(tc.minutes) * time.Minute), PnLPct: tc.pnl})
		if (trace.Rejection() != "") != tc.blocked {
			t.Fatal(tc, trace)
		}
	}
}

func TestProtectionBoundaries(t *testing.T) {
	trailing := TrailingDrawdown{ActivationPct: 5, LimitPct: 40}
	if trailing.Evaluate(10, 6).Action != ClosePosition || trailing.Evaluate(10, 5).Action != NoAction || trailing.Evaluate(10, 6.01).Action != NoAction {
		t.Fatal("利润回撤边界错误")
	}
	if EquityDrawdown(100, 90, 10).Action != ExitGrid || EquityDrawdown(100, 95, 0).Action != NoAction {
		t.Fatal("净值回撤边界错误")
	}
	if DailyLoss(-5, 100, 5).Action != PauseEntries || DailyLoss(5, 100, 5).Action != NoAction {
		t.Fatal("每日亏损边界错误")
	}
	if StopLoss(trading.PositionLong, 100, 95, 5).Action != ClosePosition || StopLoss(trading.PositionShort, 100, 105, 5).Action != ClosePosition || StopLoss(trading.PositionLong, 100, 0, 5).Action != NoAction {
		t.Fatal("止损边界错误")
	}
}

func TestGridSizingAndBudget(t *testing.T) {
	g := GridEntry{Quantity: 20, Price: 10, Investment: 100, Levels: 4, AllocatedUSD: 20, Leverage: 2}
	out, trace, err := SizeGridEntry(g)
	if err != nil || out.Quantity != 4 || trace[1].Verdict != Adjust {
		t.Fatal(out, trace, err)
	}
	g.Levels = 0
	if _, _, err := SizeGridEntry(g); err == nil {
		t.Fatal("无效网格配置")
	}
	b := GridBudget{Exposure: 50, Pending: 10, Requested: 40, Limit: 100}
	if b.Check().Verdict != Pass {
		t.Fatal(b)
	}
	for _, pending := range []float64{10.01, math.NaN(), math.Inf(1), -1} {
		b.Pending = pending
		if b.Check().Verdict != Reject {
			t.Fatal(b)
		}
	}
}
