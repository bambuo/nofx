package risk

import (
	"fmt"

	"github.com/shopspring/decimal"

	"nofx/domain/trading"
)

const (
	MaxLeverage      RuleID = "max_leverage"
	MaxPositions     RuleID = "max_positions"
	MaxPositionValue RuleID = "max_position_value"
	AvailableMargin  RuleID = "available_margin"
	MinPositionSize  RuleID = "min_position_size"
	RiskReward       RuleID = "risk_reward"
	MarginUsage      RuleID = "margin_usage"
	Confidence       RuleID = "confidence"
)

// ExecutionContext 是执行前复核使用的账户快照输入。金额与价格均为十进制，
// 由交易执行层从 AccountSnapshot 直传，行情参考价在市场层边界转换一次。
type ExecutionContext struct {
	AssetClass       AssetClass
	EquityUSD        decimal.Decimal
	AvailableBalance decimal.Decimal
	MarginUsed       decimal.Decimal
	MarginUsedKnown  bool
	ReferencePrice   decimal.Decimal
	OpenPositions    int
}

type OpenReview struct {
	Proposal    trading.OpenPosition
	Trace       Trace
	Adjustments []Check
}

type sizing struct {
	open   trading.OpenPosition
	equity decimal.Decimal
	class  AssetClass
}

func review(s sizing, trace Trace, err error) (OpenReview, error) {
	r := OpenReview{Proposal: s.open, Trace: trace}
	for _, c := range trace {
		if c.Verdict == Adjust {
			r.Adjustments = append(r.Adjustments, c)
		}
	}
	return r, err
}

// PreflightOpen 预检允许 1% 的名义价值容差，超过则拒绝整条提议。
func (p Policy) PreflightOpen(open trading.OpenPosition, equity decimal.Decimal, class AssetClass) (OpenReview, error) {
	rules := Pipeline[sizing]{
		{"proposal", validProposal},
		{MaxLeverage, p.limitLeverage},
		{"equity", validEquity},
		{MaxPositionValue, p.checkNotional},
		{"min_entry", p.checkEntry},
	}
	// 实盘强制检查使用交易所报价，预检阶段保留对历史策略的兼容。
	if !p.limits.EnforceMarketRiskReward {
		rules = append(rules, Rule[sizing]{RiskReward, p.checkEstimatedReward})
	}
	rules = append(rules, Rule[sizing]{Confidence, p.observeConfidence})
	return review(rules.Run(sizing{open, equity, class}))
}

// ReviewOpenForExecution 使用新快照依次缩减杠杆、名义价值、保证金占用，最后检查最小仓位。
func (p Policy) ReviewOpenForExecution(open trading.OpenPosition, ctx ExecutionContext) (OpenReview, error) {
	rules := Pipeline[sizing]{
		{MaxPositions, p.positionCount(ctx.OpenPositions)},
		{"proposal", validProposal},
		{MaxLeverage, p.limitLeverage},
		{"equity", validEquity},
		{MaxPositionValue, p.capNotional},
		{AvailableMargin, availableMargin(ctx.AvailableBalance)},
		{MinPositionSize, p.checkMinimum},
		{Confidence, p.enforceConfidence},
		{MarginUsage, p.checkMarginUsage(ctx.MarginUsed, ctx.MarginUsedKnown)},
		{"market_risk_reward", p.checkMarketReward(ctx.ReferencePrice)},
	}
	return review(rules.Run(sizing{open, ctx.EquityUSD, ctx.AssetClass}))
}

func validProposal(s *sizing) Check {
	if s.open.Leverage() <= 0 || !s.open.Notional().IsPositive() || s.open.Symbol() == "" {
		return unavailable("无效的开仓提议")
	}
	return pass()
}

func validEquity(s *sizing) Check {
	if !s.equity.IsPositive() {
		return unavailable("account equity must be greater than 0 and finite")
	}
	return pass()
}

func (p Policy) positionCount(n int) func(*sizing) Check {
	return func(*sizing) Check {
		if n < 0 {
			return unavailable("持仓数量无效")
		}
		if n >= p.limits.MaxPositions {
			return reject("❌ [RISK CONTROL] Already at max positions (%d/%d)", n, p.limits.MaxPositions)
		}
		return pass()
	}
}

func (p Policy) limitLeverage(s *sizing) Check {
	limit, before := p.maxLeverage(s.class), s.open.Leverage()
	if before <= limit {
		return pass()
	}
	s.open = s.open.WithSizing(limit, s.open.Notional())
	return adjusted(float64(before), float64(limit), fmt.Sprintf("杠杆从 %d 倍降至 %d 倍", before, limit))
}

func (p Policy) checkNotional(s *sizing) Check {
	ratio := p.maxNotionalRatio(s.class)
	limit := s.equity.Mul(ratio)
	if s.open.Notional().GreaterThan(limit.Mul(notionalTolerance)) {
		return reject("single coin position value cannot exceed %s USDT (%s x account equity), actual: %s", limit.Round(0), ratio.StringFixed(1), s.open.Notional().Round(0))
	}
	return pass()
}

func (p Policy) checkEntry(s *sizing) Check {
	minEntry := p.minPreflightEntry(s.class)
	if s.open.Notional().LessThan(minEntry) {
		return reject("opening amount too small (%s USDT), must be ≥%s USDT", s.open.Notional().StringFixed(2), minEntry.StringFixed(2))
	}
	return pass()
}

func (p Policy) capNotional(s *sizing) Check {
	limit, before := s.equity.Mul(p.maxNotionalRatio(s.class)), s.open.Notional()
	if before.LessThanOrEqual(limit) {
		return pass()
	}
	s.open = s.open.WithSizing(s.open.Leverage(), limit)
	return adjusted(before.InexactFloat64(), limit.InexactFloat64(), fmt.Sprintf("按账户净值将仓位从 %s 限制到 %s USDT", before.StringFixed(2), limit.StringFixed(2)))
}

// 名义价值容差与保证金缓冲，均以十进制参与计算。
var (
	notionalTolerance = decimal.RequireFromString("1.01")
	overheadCost      = decimal.RequireFromString("1.01")
	feeReserve        = decimal.RequireFromString("0.001")
	safetyReserve     = decimal.RequireFromString("0.98")
)

func availableMargin(balance decimal.Decimal) func(*sizing) Check {
	return func(s *sizing) Check {
		if balance.IsNegative() {
			return unavailable("❌ [RISK CONTROL] Invalid available balance")
		}
		// 预留保证金附加成本、手续费和价格波动缓冲。
		maxAffordable := balance.Div(overheadCost.Div(decimal.NewFromInt(int64(s.open.Leverage()))).Add(feeReserve))
		before := s.open.Notional()
		if before.LessThanOrEqual(maxAffordable) {
			return pass()
		}
		actual := maxAffordable.Mul(safetyReserve)
		s.open = s.open.WithSizing(s.open.Leverage(), actual)
		return adjusted(before.InexactFloat64(), actual.InexactFloat64(), fmt.Sprintf("可用保证金不足，将仓位从 %s 缩减至 %s USDT", before.StringFixed(2), actual.StringFixed(2)))
	}
}

func (p Policy) checkMinimum(s *sizing) Check {
	if s.open.Notional().LessThan(p.dec.minPositionSizeUSD) {
		return reject("❌ [RISK CONTROL] Position %s USDT below minimum (%s USDT)", s.open.Notional().StringFixed(2), p.dec.minPositionSizeUSD.StringFixed(2))
	}
	return pass()
}

// MarketPrice 在执行层将名义价值换算成数量之前检查价格。
func MarketPrice(price decimal.Decimal) Check {
	c := pass()
	if !price.IsPositive() {
		c = unavailable("行情价格无效，无法计算开仓数量")
	}
	c.ID = "market_price"
	return c
}
