package risk

import (
	"fmt"

	"github.com/shopspring/decimal"

	"nofx/domain/trading"
)

// 预检没有实时价格，保留旧的 20% 隐含入场点以兼容历史决策。
// 它通常产生固定的 4:1，不能代替基于真实行情的执行评估。
func (p Policy) checkEstimatedReward(s *sizing) Check {
	stop, target := s.open.StopLoss(), s.open.TakeProfit()
	implicitShare := decimal.RequireFromString("0.2")
	entry := stop.Add(target.Sub(stop).Mul(implicitShare))
	rr, risk, reward := rewardAt(s.open, entry)
	if rr.LessThan(p.dec.minRiskRewardRatio) {
		return reject("risk/reward ratio too low (%s:1), must be ≥%s:1 [risk: %s%% reward: %s%%] [stop loss: %s take profit: %s]",
			rr.StringFixed(2), p.dec.minRiskRewardRatio.StringFixed(1), risk.StringFixed(2), reward.StringFixed(2), stop.StringFixed(2), target.StringFixed(2))
	}
	return pass()
}

func rewardAt(open trading.OpenPosition, entry decimal.Decimal) (ratio, risk, reward decimal.Decimal) {
	zero := decimal.Zero
	if !entry.IsPositive() {
		return zero, zero, zero
	}
	hundred := decimal.NewFromInt(100)
	risk = entry.Sub(open.StopLoss()).Div(entry).Mul(hundred)
	reward = open.TakeProfit().Sub(entry).Div(entry).Mul(hundred)
	if open.Side() == trading.PositionShort {
		risk, reward = risk.Neg(), reward.Neg()
	}
	if risk.IsPositive() {
		ratio = reward.Div(risk)
	}
	return
}

func ruleViolation(enforce bool, message string) Check {
	if enforce {
		return Check{Verdict: Reject, Message: message}
	}
	return warning(message)
}

func ruleDataMissing(enforce bool, message string) Check {
	if enforce {
		return unavailable(message)
	}
	return warning(message)
}

func (p Policy) checkMarketReward(price decimal.Decimal) func(*sizing) Check {
	return func(s *sizing) Check {
		if !price.IsPositive() {
			return ruleDataMissing(p.limits.EnforceMarketRiskReward, "缺少参考行情，无法评估盈亏比")
		}
		ratio, _, _ := rewardAt(s.open, price)
		if !ratio.IsPositive() || ratio.LessThan(p.dec.minRiskRewardRatio) {
			return ruleViolation(p.limits.EnforceMarketRiskReward, fmt.Sprintf("参考价 %s 下盈亏比 %s，最低 %s", price, ratio.StringFixed(2), p.dec.minRiskRewardRatio.StringFixed(2)))
		}
		return pass()
	}
}

func (p Policy) observeConfidence(s *sizing) Check {
	if s.open.Confidence() < p.limits.MinConfidence {
		return warning(fmt.Sprintf("置信度 %d 低于 %d", s.open.Confidence(), p.limits.MinConfidence))
	}
	return pass()
}

func (p Policy) enforceConfidence(s *sizing) Check {
	if !p.limits.EnforceMinConfidence {
		return pass()
	}
	check := p.observeConfidence(s)
	if check.Verdict == Warn {
		check.Verdict = Reject
	}
	return check
}

func (p Policy) checkMarginUsage(used decimal.Decimal, known bool) func(*sizing) Check {
	return func(s *sizing) Check {
		enforce := p.limits.EnforceMaxMarginUsage
		one := decimal.NewFromInt(1)
		if !p.dec.maxMarginUsage.IsPositive() || p.dec.maxMarginUsage.GreaterThan(one) {
			if enforce {
				return unavailable("最大保证金利用率配置无效")
			}
			return pass()
		}
		if enforce && !known {
			return unavailable("缺少可信的账户保证金或权益数据，无法执行保证金利用率限制")
		}
		if used.IsNegative() {
			return ruleDataMissing(enforce, "已用保证金无效，无法评估利用率")
		}
		hundred := decimal.NewFromInt(100)
		usage := used.Add(s.open.Notional().Div(decimal.NewFromInt(int64(s.open.Leverage())))).Div(s.equity)
		if usage.GreaterThan(p.dec.maxMarginUsage) {
			return ruleViolation(enforce, fmt.Sprintf("预计保证金利用率 %s%% 超过 %s%%", usage.Mul(hundred).StringFixed(2), p.dec.maxMarginUsage.Mul(hundred).StringFixed(2)))
		}
		return pass()
	}
}
