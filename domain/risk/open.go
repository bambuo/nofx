package risk

import (
	"fmt"
	"math"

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

type ExecutionContext struct {
	AssetClass       AssetClass
	EquityUSD        float64
	AvailableBalance float64
	MarginUsed       float64
	MarginUsedKnown  bool
	ReferencePrice   float64
	OpenPositions    int
}

type OpenReview struct {
	Proposal    trading.OpenPosition
	Trace       Trace
	Adjustments []Check
}

type sizing struct {
	open   trading.OpenPosition
	equity float64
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
func (p Policy) PreflightOpen(open trading.OpenPosition, equity float64, class AssetClass) (OpenReview, error) {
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
	if s.open.Leverage() <= 0 || !positive(s.open.NotionalUSD()) || s.open.Symbol() == "" {
		return unavailable("无效的开仓提议")
	}
	return pass()
}

func validEquity(s *sizing) Check {
	if !positive(s.equity) {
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
	s.open = s.open.WithSizing(limit, s.open.NotionalUSD())
	return adjusted(float64(before), float64(limit), fmt.Sprintf("杠杆从 %d 倍降至 %d 倍", before, limit))
}

func (p Policy) checkNotional(s *sizing) Check {
	ratio := p.maxNotionalRatio(s.class)
	limit := s.equity * ratio
	if s.open.NotionalUSD() > limit*1.01 {
		return reject("single coin position value cannot exceed %.0f USDT (%.1fx account equity), actual: %.0f", limit, ratio, s.open.NotionalUSD())
	}
	return pass()
}

func (p Policy) checkEntry(s *sizing) Check {
	minEntry := p.minPreflightEntry(s.class)
	if s.open.NotionalUSD() < minEntry {
		return reject("opening amount too small (%.2f USDT), must be ≥%.2f USDT", s.open.NotionalUSD(), minEntry)
	}
	return pass()
}

func (p Policy) capNotional(s *sizing) Check {
	limit, before := s.equity*p.maxNotionalRatio(s.class), s.open.NotionalUSD()
	if before <= limit {
		return pass()
	}
	s.open = s.open.WithSizing(s.open.Leverage(), limit)
	return adjusted(before, limit, fmt.Sprintf("按账户净值将仓位从 %.2f 限制到 %.2f USDT", before, limit))
}

func availableMargin(balance float64) func(*sizing) Check {
	return func(s *sizing) Check {
		if balance < 0 || math.IsNaN(balance) || math.IsInf(balance, 0) {
			return unavailable("❌ [RISK CONTROL] Invalid available balance")
		}
		// 预留保证金附加成本、手续费和价格波动缓冲。
		const overhead, fee, safety = 1.01, 0.001, 0.98
		maxAffordable := balance / (overhead/float64(s.open.Leverage()) + fee)
		before := s.open.NotionalUSD()
		if before <= maxAffordable {
			return pass()
		}
		actual := maxAffordable * safety
		s.open = s.open.WithSizing(s.open.Leverage(), actual)
		return adjusted(before, actual, fmt.Sprintf("可用保证金不足，将仓位从 %.2f 缩减至 %.2f USDT", before, actual))
	}
}

func (p Policy) checkMinimum(s *sizing) Check {
	if s.open.NotionalUSD() < p.limits.MinPositionSizeUSD {
		return reject("❌ [RISK CONTROL] Position %.2f USDT below minimum (%.2f USDT)", s.open.NotionalUSD(), p.limits.MinPositionSizeUSD)
	}
	return pass()
}

// MarketPrice 在执行层将名义价值换算成数量之前检查价格。
func MarketPrice(price float64) Check {
	c := pass()
	if !positive(price) {
		c = unavailable("行情价格无效，无法计算开仓数量")
	}
	c.ID = "market_price"
	return c
}
