package risk

import (
	"encoding/json"
	"flag"
	"math"
	"os"
	"strconv"
	"testing"

	"github.com/shopspring/decimal"

	"nofx/domain/trading"
)

// 黄金回放基准：固定提议、账户快照与风控开关，记录预检/执行复核的
// 判定序列、调整前后数值和最终名义价值。数值收敛（float → decimal）后
// 用同一批输入回放，判定与杠杆必须完全一致，数值差异按签收容差比较。
// 消息文案允许随格式化方式变化，只入档不参与断言。
var goldenUpdate = flag.Bool("golden-update", false, "重写黄金基线文件")

const goldenBaselinePath = "testdata/golden_sizing_baseline.json"

const goldenRelativeTolerance = 1e-9

type goldenLimits struct {
	EnforceMarketRiskReward      bool    `json:"enforce_market_risk_reward"`
	EnforceMaxMarginUsage        bool    `json:"enforce_max_margin_usage"`
	EnforceMinConfidence         bool    `json:"enforce_min_confidence"`
	MaxPositions                 int     `json:"max_positions"`
	MajorMaxLeverage             int     `json:"major_max_leverage"`
	AltcoinMaxLeverage           int     `json:"altcoin_max_leverage"`
	MajorMaxPositionValueRatio   float64 `json:"major_max_position_value_ratio"`
	AltcoinMaxPositionValueRatio float64 `json:"altcoin_max_position_value_ratio"`
	MinPositionSizeUSD           float64 `json:"min_position_size_usd"`
	BTCETHMinEntryUSD            float64 `json:"btceth_min_entry_usd"`
	AltcoinMinEntryUSD           float64 `json:"altcoin_min_entry_usd"`
	MinRiskRewardRatio           float64 `json:"min_risk_reward_ratio"`
	MaxMarginUsage               float64 `json:"max_margin_usage"`
	MinConfidence                int     `json:"min_confidence"`
}

type goldenCase struct {
	Name             string       `json:"name"`
	Mode             string       `json:"mode"` // "review" 或 "preflight"
	Symbol           string       `json:"symbol"`
	Side             string       `json:"side"`
	Leverage         int          `json:"leverage"`
	NotionalUSD      float64      `json:"notional_usd"`
	StopLoss         float64      `json:"stop_loss"`
	TakeProfit       float64      `json:"take_profit"`
	Confidence       int          `json:"confidence"`
	IsXYZ            bool         `json:"is_xyz"`
	Class            string       `json:"class"`
	Limits           goldenLimits `json:"limits"`
	EquityUSD        float64      `json:"equity_usd"`
	AvailableBalance float64      `json:"available_balance"`
	MarginUsed       float64      `json:"margin_used"`
	MarginUsedKnown  bool         `json:"margin_used_known"`
	ReferencePrice   float64      `json:"reference_price"`
	OpenPositions    int          `json:"open_positions"`
}

type goldenCheck struct {
	ID      string  `json:"id"`
	Verdict string  `json:"verdict"`
	Before  float64 `json:"before,omitempty"`
	After   float64 `json:"after,omitempty"`
	Message string  `json:"message,omitempty"`
}

type goldenResult struct {
	Name          string        `json:"name"`
	Failed        bool          `json:"failed"`
	FinalLeverage int           `json:"final_leverage"`
	FinalNotional float64       `json:"final_notional"`
	FinalQuantity float64       `json:"final_quantity"`
	Trace         []goldenCheck `json:"trace"`
}

type goldenBaseline struct {
	RelativeTolerance float64          `json:"relative_tolerance"`
	Cases             []goldenResult   `json:"cases"`
	Divisions         []goldenDivision `json:"divisions"`
}

type goldenDivision struct {
	Name             string  `json:"name"`
	NotionalUSD      float64 `json:"notional_usd"`
	Price            float64 `json:"price"`
	ExpectedQuantity float64 `json:"expected_quantity"`
}

func goldenLimitsFrom(l Limits) goldenLimits {
	return goldenLimits{
		EnforceMarketRiskReward:      l.EnforceMarketRiskReward,
		EnforceMaxMarginUsage:        l.EnforceMaxMarginUsage,
		EnforceMinConfidence:         l.EnforceMinConfidence,
		MaxPositions:                 l.MaxPositions,
		MajorMaxLeverage:             l.MajorMaxLeverage,
		AltcoinMaxLeverage:           l.AltcoinMaxLeverage,
		MajorMaxPositionValueRatio:   l.MajorMaxPositionValueRatio,
		AltcoinMaxPositionValueRatio: l.AltcoinMaxPositionValueRatio,
		MinPositionSizeUSD:           l.MinPositionSizeUSD,
		BTCETHMinEntryUSD:            l.BTCETHMinEntryUSD,
		AltcoinMinEntryUSD:           l.AltcoinMinEntryUSD,
		MinRiskRewardRatio:           l.MinRiskRewardRatio,
		MaxMarginUsage:               l.MaxMarginUsage,
		MinConfidence:                l.MinConfidence,
	}
}

func goldenPolicy(l goldenLimits) Policy {
	return NewPolicy(Limits{
		EnforceMarketRiskReward:      l.EnforceMarketRiskReward,
		EnforceMaxMarginUsage:        l.EnforceMaxMarginUsage,
		EnforceMinConfidence:         l.EnforceMinConfidence,
		MaxPositions:                 l.MaxPositions,
		MajorMaxLeverage:             l.MajorMaxLeverage,
		AltcoinMaxLeverage:           l.AltcoinMaxLeverage,
		MajorMaxPositionValueRatio:   l.MajorMaxPositionValueRatio,
		AltcoinMaxPositionValueRatio: l.AltcoinMaxPositionValueRatio,
		MinPositionSizeUSD:           l.MinPositionSizeUSD,
		BTCETHMinEntryUSD:            l.BTCETHMinEntryUSD,
		AltcoinMinEntryUSD:           l.AltcoinMinEntryUSD,
		MinRiskRewardRatio:           l.MinRiskRewardRatio,
		MaxMarginUsage:               l.MaxMarginUsage,
		MinConfidence:                l.MinConfidence,
	})
}

func goldenOpen(t *testing.T, c goldenCase) trading.OpenPosition {
	t.Helper()
	side := trading.PositionLong
	if c.Side == "short" {
		side = trading.PositionShort
	}
	open, err := trading.NewOpenPosition(trading.OpenPositionInput{
		Symbol: c.Symbol, Side: side, Leverage: c.Leverage,
		NotionalUSD: c.NotionalUSD, StopLoss: c.StopLoss, TakeProfit: c.TakeProfit,
		Confidence: c.Confidence,
	})
	if err != nil {
		t.Fatalf("构造提议 %s 失败: %v", c.Name, err)
	}
	return open
}

func goldenClass(c goldenCase) AssetClass {
	if c.Class != "" {
		switch c.Class {
		case "btceth":
			return AssetBTCETH
		case "xyz":
			return AssetXYZ
		default:
			return AssetAltcoin
		}
	}
	return ClassifyAsset(c.Symbol, c.IsXYZ)
}

func goldenTrace(trace Trace) []goldenCheck {
	out := make([]goldenCheck, 0, len(trace))
	for _, c := range trace {
		out = append(out, goldenCheck{ID: string(c.ID), Verdict: string(c.Verdict), Before: c.Before, After: c.After, Message: c.Message})
	}
	return out
}

func goldenCases() []goldenCase {
	limitsDefault := goldenLimitsFrom(DefaultLimits())
	limitsMargin := limitsDefault
	limitsMargin.EnforceMaxMarginUsage = true
	limitsMargin.MaxMarginUsage = 0.8
	limitsConfidence := limitsDefault
	limitsConfidence.EnforceMinConfidence = true
	limitsConfidence.MinConfidence = 80
	limitsReward := limitsDefault
	limitsReward.EnforceMarketRiskReward = true
	limitsConfidenceWarn := limitsDefault
	limitsConfidenceWarn.MinConfidence = 80

	return []goldenCase{
		{Name: "altcoin_typical_pass", Mode: "review", Symbol: "SOLUSDT", Side: "long", Leverage: 3, NotionalUSD: 100, StopLoss: 90, TakeProfit: 130, Confidence: 60, Limits: limitsDefault, EquityUSD: 1000, AvailableBalance: 800, MarginUsed: 100, MarginUsedKnown: true, ReferencePrice: 100},
		{Name: "altcoin_cap_notional_adjust", Mode: "review", Symbol: "SOLUSDT", Side: "long", Leverage: 3, NotionalUSD: 5000, StopLoss: 90, TakeProfit: 130, Confidence: 60, Limits: limitsDefault, EquityUSD: 1000, AvailableBalance: 8000, MarginUsed: 100, MarginUsedKnown: true, ReferencePrice: 100},
		{Name: "btc_cap_notional_adjust", Mode: "review", Symbol: "BTCUSDT", Side: "long", Leverage: 10, NotionalUSD: 6000, StopLoss: 95000, TakeProfit: 130000, Confidence: 60, Limits: limitsDefault, EquityUSD: 1000, AvailableBalance: 8000, MarginUsed: 100, MarginUsedKnown: true, ReferencePrice: 100000},
		{Name: "altcoin_leverage_adjust", Mode: "review", Symbol: "SOLUSDT", Side: "long", Leverage: 20, NotionalUSD: 200, StopLoss: 90, TakeProfit: 130, Confidence: 60, Limits: limitsDefault, EquityUSD: 1000, AvailableBalance: 800, MarginUsed: 100, MarginUsedKnown: true, ReferencePrice: 100},
		{Name: "btc_leverage_adjust", Mode: "review", Symbol: "BTCUSDT", Side: "long", Leverage: 20, NotionalUSD: 200, StopLoss: 95000, TakeProfit: 130000, Confidence: 60, Limits: limitsDefault, EquityUSD: 1000, AvailableBalance: 800, MarginUsed: 100, MarginUsedKnown: true, ReferencePrice: 100000},
		{Name: "available_margin_adjust", Mode: "review", Symbol: "SOLUSDT", Side: "long", Leverage: 10, NotionalUSD: 1000, StopLoss: 90, TakeProfit: 130, Confidence: 60, Limits: limitsDefault, EquityUSD: 1000, AvailableBalance: 100, MarginUsed: 900, MarginUsedKnown: true, ReferencePrice: 100},
		{Name: "min_position_reject", Mode: "review", Symbol: "SOLUSDT", Side: "long", Leverage: 3, NotionalUSD: 5, StopLoss: 90, TakeProfit: 130, Confidence: 60, Limits: limitsDefault, EquityUSD: 1000, AvailableBalance: 800, MarginUsed: 100, MarginUsedKnown: true, ReferencePrice: 100},
		{Name: "margin_usage_reject", Mode: "review", Symbol: "SOLUSDT", Side: "long", Leverage: 10, NotionalUSD: 50, StopLoss: 90, TakeProfit: 130, Confidence: 60, Limits: limitsMargin, EquityUSD: 100, AvailableBalance: 15, MarginUsed: 80, MarginUsedKnown: true, ReferencePrice: 100},
		{Name: "margin_usage_pass", Mode: "review", Symbol: "SOLUSDT", Side: "long", Leverage: 10, NotionalUSD: 12, StopLoss: 90, TakeProfit: 130, Confidence: 60, Limits: limitsMargin, EquityUSD: 100, AvailableBalance: 15, MarginUsed: 76, MarginUsedKnown: true, ReferencePrice: 100},
		{Name: "margin_usage_unknown_unavailable", Mode: "review", Symbol: "SOLUSDT", Side: "long", Leverage: 10, NotionalUSD: 20, StopLoss: 90, TakeProfit: 130, Confidence: 60, Limits: limitsMargin, EquityUSD: 100, AvailableBalance: 15, MarginUsed: 0, MarginUsedKnown: false, ReferencePrice: 100},
		{Name: "confidence_reject", Mode: "review", Symbol: "SOLUSDT", Side: "long", Leverage: 3, NotionalUSD: 100, StopLoss: 90, TakeProfit: 130, Confidence: 60, Limits: limitsConfidence, EquityUSD: 1000, AvailableBalance: 800, MarginUsed: 100, MarginUsedKnown: true, ReferencePrice: 100},
		{Name: "market_reward_reject", Mode: "review", Symbol: "SOLUSDT", Side: "long", Leverage: 3, NotionalUSD: 100, StopLoss: 90, TakeProfit: 120, Confidence: 60, Limits: limitsReward, EquityUSD: 1000, AvailableBalance: 800, MarginUsed: 100, MarginUsedKnown: true, ReferencePrice: 100},
		{Name: "market_reward_pass", Mode: "review", Symbol: "SOLUSDT", Side: "long", Leverage: 3, NotionalUSD: 100, StopLoss: 90, TakeProfit: 130, Confidence: 60, Limits: limitsReward, EquityUSD: 1000, AvailableBalance: 800, MarginUsed: 100, MarginUsedKnown: true, ReferencePrice: 100},
		{Name: "max_positions_reject", Mode: "review", Symbol: "SOLUSDT", Side: "long", Leverage: 3, NotionalUSD: 100, StopLoss: 90, TakeProfit: 130, Confidence: 60, Limits: limitsDefault, EquityUSD: 1000, AvailableBalance: 800, MarginUsed: 100, MarginUsedKnown: true, ReferencePrice: 100, OpenPositions: 3},
		{Name: "invalid_equity_unavailable", Mode: "review", Symbol: "SOLUSDT", Side: "long", Leverage: 3, NotionalUSD: 100, StopLoss: 90, TakeProfit: 130, Confidence: 60, Limits: limitsDefault, EquityUSD: 0, AvailableBalance: 800, MarginUsed: 100, MarginUsedKnown: true, ReferencePrice: 100},
		{Name: "xyz_major_limits", Mode: "review", Symbol: "AAPL", Side: "long", Leverage: 10, NotionalUSD: 6000, StopLoss: 210, TakeProfit: 280, Confidence: 60, IsXYZ: true, Limits: limitsDefault, EquityUSD: 1000, AvailableBalance: 8000, MarginUsed: 100, MarginUsedKnown: true, ReferencePrice: 250},
		{Name: "short_side_reward", Mode: "review", Symbol: "SOLUSDT", Side: "short", Leverage: 3, NotionalUSD: 100, StopLoss: 110, TakeProfit: 70, Confidence: 60, Limits: limitsReward, EquityUSD: 1000, AvailableBalance: 800, MarginUsed: 100, MarginUsedKnown: true, ReferencePrice: 100},
		{Name: "preflight_typical_pass", Mode: "preflight", Symbol: "SOLUSDT", Side: "long", Leverage: 3, NotionalUSD: 100, StopLoss: 90, TakeProfit: 130, Confidence: 60, Limits: limitsDefault, EquityUSD: 100},
		{Name: "preflight_min_entry_btceth_reject", Mode: "preflight", Symbol: "BTCUSDT", Side: "long", Leverage: 3, NotionalUSD: 30, StopLoss: 95000, TakeProfit: 130000, Confidence: 60, Limits: limitsDefault, EquityUSD: 100},
		{Name: "preflight_notional_exceed_reject", Mode: "preflight", Symbol: "SOLUSDT", Side: "long", Leverage: 3, NotionalUSD: 2000, StopLoss: 90, TakeProfit: 130, Confidence: 60, Limits: limitsDefault, EquityUSD: 100},
		{Name: "preflight_estimated_reward_pass", Mode: "preflight", Symbol: "SOLUSDT", Side: "long", Leverage: 3, NotionalUSD: 100, StopLoss: 90, TakeProfit: 120, Confidence: 60, Limits: limitsDefault, EquityUSD: 100},
		{Name: "preflight_confidence_warn", Mode: "preflight", Symbol: "SOLUSDT", Side: "long", Leverage: 3, NotionalUSD: 100, StopLoss: 90, TakeProfit: 130, Confidence: 10, Limits: limitsConfidenceWarn, EquityUSD: 100},
	}
}

func goldenDivisions() []goldenDivision {
	return []goldenDivision{
		{Name: "typical", NotionalUSD: 100, Price: 100},
		{Name: "odd_price", NotionalUSD: 123.45, Price: 7.77},
		{Name: "small_notional_high_price", NotionalUSD: 12, Price: 98765.43},
		{Name: "large_notional_low_price", NotionalUSD: 5000, Price: 0.1234},
		{Name: "repeating_decimal", NotionalUSD: 100, Price: 3},
		{Name: "sub_cent_price", NotionalUSD: 50, Price: 0.001},
	}
}

func goldenDecimal(v float64) decimal.Decimal {
	return decimal.NewFromFloat(v)
}

func TestGoldenSizingReplay(t *testing.T) {
	cases := goldenCases()
	results := make([]goldenResult, 0, len(cases))
	for _, c := range cases {
		policy := goldenPolicy(c.Limits)
		open := goldenOpen(t, c)
		res := goldenResult{Name: c.Name}
		var review OpenReview
		var err error
		if c.Mode == "preflight" {
			review, err = policy.PreflightOpen(open, goldenDecimal(c.EquityUSD), goldenClass(c))
		} else {
			review, err = policy.ReviewOpenForExecution(open, ExecutionContext{
				AssetClass:       goldenClass(c),
				EquityUSD:        goldenDecimal(c.EquityUSD),
				AvailableBalance: goldenDecimal(c.AvailableBalance),
				MarginUsed:       goldenDecimal(c.MarginUsed),
				MarginUsedKnown:  c.MarginUsedKnown,
				ReferencePrice:   goldenDecimal(c.ReferencePrice),
				OpenPositions:    c.OpenPositions,
			})
		}
		res.Failed = err != nil
		res.Trace = goldenTrace(review.Trace)
		res.FinalLeverage = review.Proposal.Leverage()
		res.FinalNotional = review.Proposal.Notional().InexactFloat64()
		if c.Mode == "review" && c.ReferencePrice > 0 {
			qty, qtyErr := trading.QuantityFromNotional(review.Proposal.Notional(), goldenDecimal(c.ReferencePrice))
			if qtyErr == nil {
				res.FinalQuantity = qty.Decimal().InexactFloat64()
			}
		}
		results = append(results, res)
	}

	divisions := goldenDivisions()
	divisionResults := make([]goldenDivision, 0, len(divisions))
	for _, d := range divisions {
		qty, err := trading.QuantityFromNotional(goldenDecimal(d.NotionalUSD), goldenDecimal(d.Price))
		if err != nil {
			t.Fatalf("除法用例 %s 失败: %v", d.Name, err)
		}
		d.ExpectedQuantity = qty.Decimal().InexactFloat64()
		divisionResults = append(divisionResults, d)
	}

	if *goldenUpdate {
		baseline := goldenBaseline{RelativeTolerance: goldenRelativeTolerance, Cases: results, Divisions: divisionResults}
		data, err := json.MarshalIndent(baseline, "", "  ")
		if err != nil {
			t.Fatalf("序列化基线失败: %v", err)
		}
		if err := os.WriteFile(goldenBaselinePath, append(data, '\n'), 0o644); err != nil {
			t.Fatalf("写入基线失败: %v", err)
		}
		t.Logf("已重写黄金基线 %s", goldenBaselinePath)
		return
	}

	data, err := os.ReadFile(goldenBaselinePath)
	if err != nil {
		t.Fatalf("读取黄金基线失败（先用 -golden-update 生成）: %v", err)
	}
	var baseline goldenBaseline
	if err := json.Unmarshal(data, &baseline); err != nil {
		t.Fatalf("解析黄金基线失败: %v", err)
	}
	if len(baseline.Cases) != len(results) {
		t.Fatalf("用例数量变化：基线 %d，当前 %d；需重新生成基线", len(baseline.Cases), len(results))
	}
	tolerance := baseline.RelativeTolerance
	if tolerance <= 0 {
		tolerance = goldenRelativeTolerance
	}
	byName := make(map[string]goldenResult, len(results))
	for _, r := range results {
		byName[r.Name] = r
	}
	diffs := 0
	for _, want := range baseline.Cases {
		got, ok := byName[want.Name]
		if !ok {
			t.Errorf("缺少用例 %s", want.Name)
			diffs++
			continue
		}
		if got.Failed != want.Failed {
			t.Errorf("%s: 失败状态不一致：基线 %v，当前 %v", want.Name, want.Failed, got.Failed)
			diffs++
		}
		if got.FinalLeverage != want.FinalLeverage {
			t.Errorf("%s: 最终杠杆不一致：基线 %d，当前 %d", want.Name, want.FinalLeverage, got.FinalLeverage)
			diffs++
		}
		diffs += compareGoldenFloat(t, want.Name+"/final_notional", want.FinalNotional, got.FinalNotional, tolerance)
		diffs += compareGoldenFloat(t, want.Name+"/final_quantity", want.FinalQuantity, got.FinalQuantity, tolerance)
		if len(got.Trace) != len(want.Trace) {
			t.Errorf("%s: 风控轨迹长度不一致：基线 %d，当前 %d", want.Name, len(want.Trace), len(got.Trace))
			diffs++
			continue
		}
		for i, wc := range want.Trace {
			gc := got.Trace[i]
			if wc.ID != gc.ID || wc.Verdict != gc.Verdict {
				t.Errorf("%s/trace[%d]: 规则或判定不一致：基线 %s/%s，当前 %s/%s", want.Name, i, wc.ID, wc.Verdict, gc.ID, gc.Verdict)
				diffs++
			}
			diffs += compareGoldenFloat(t, want.Name+"/trace["+strconv.Itoa(i)+"]/before", wc.Before, gc.Before, tolerance)
			diffs += compareGoldenFloat(t, want.Name+"/trace["+strconv.Itoa(i)+"]/after", wc.After, gc.After, tolerance)
		}
	}
	byDiv := make(map[string]goldenDivision, len(divisionResults))
	for _, d := range divisionResults {
		byDiv[d.Name] = d
	}
	for _, want := range baseline.Divisions {
		got, ok := byDiv[want.Name]
		if !ok {
			t.Errorf("缺少除法用例 %s", want.Name)
			diffs++
			continue
		}
		diffs += compareGoldenFloat(t, want.Name+"/quantity", want.ExpectedQuantity, got.ExpectedQuantity, tolerance)
	}
	if diffs > 0 {
		t.Fatalf("黄金回放共 %d 处差异，需逐条签收", diffs)
	}
}

func compareGoldenFloat(t *testing.T, label string, want, got, tolerance float64) int {
	t.Helper()
	if math.IsNaN(want) || math.IsInf(want, 0) {
		if math.IsNaN(got) || math.IsInf(got, 0) {
			return 0
		}
		t.Errorf("%s: 基线 %v，当前 %v（基线为非有限值）", label, want, got)
		return 1
	}
	if got == want {
		return 0
	}
	denom := math.Abs(want)
	if denom == 0 {
		denom = 1
	}
	if math.Abs(got-want)/denom > tolerance {
		t.Errorf("%s: 基线 %.17g，当前 %.17g，超出容差 %g", label, want, got, tolerance)
		return 1
	}
	return 0
}
