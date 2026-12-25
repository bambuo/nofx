package risk

import (
	"fmt"
	"math"

	"nofx/domain/trading"
)

// 预检没有实时价格，保留旧的 20% 隐含入场点以兼容历史决策。
// 它通常产生固定的 4:1，不能代替基于真实行情的执行评估。
func (p Policy) checkEstimatedReward(s *sizing) Check {
	stop, target := s.open.StopLoss(), s.open.TakeProfit()
	entry := stop + (target-stop)*0.2
	rr, risk, reward := rewardAt(s.open, entry)
	if rr < p.limits.MinRiskRewardRatio {
		return reject("risk/reward ratio too low (%.2f:1), must be ≥%.1f:1 [risk: %.2f%% reward: %.2f%%] [stop loss: %.2f take profit: %.2f]", rr, p.limits.MinRiskRewardRatio, risk, reward, stop, target)
	}
	return pass()
}

func rewardAt(open trading.OpenPosition, entry float64) (ratio, risk, reward float64) {
	if !positive(entry) {
		return 0, 0, 0
	}
	risk = (entry - open.StopLoss()) / entry * 100
	reward = (open.TakeProfit() - entry) / entry * 100
	if open.Side() == trading.PositionShort {
		risk, reward = -risk, -reward
	}
	if risk > 0 {
		ratio = reward / risk
	}
	return
}

// 以下规则仅记录偏差，未将 AI 指导项升级为强制交易限制。
func (p Policy) observeReward(price float64) func(*sizing) Check {
	return func(s *sizing) Check {
		if !positive(price) {
			return warning("缺少参考行情，无法评估盈亏比")
		}
		ratio, _, _ := rewardAt(s.open, price)
		if !positive(ratio) || ratio < p.limits.MinRiskRewardRatio {
			return warning(fmt.Sprintf("参考价 %.8g 下盈亏比 %.2f，最低 %.2f", price, ratio, p.limits.MinRiskRewardRatio))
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

func (p Policy) observeMargin(used float64) func(*sizing) Check {
	return func(s *sizing) Check {
		if p.limits.MaxMarginUsage <= 0 {
			return pass()
		}
		if used < 0 || math.IsNaN(used) || math.IsInf(used, 0) {
			return warning("已用保证金无效，无法评估利用率")
		}
		usage := (used + s.open.NotionalUSD()/float64(s.open.Leverage())) / s.equity
		if usage > p.limits.MaxMarginUsage {
			return warning(fmt.Sprintf("预计保证金利用率 %.2f%% 超过 %.2f%%", usage*100, p.limits.MaxMarginUsage*100))
		}
		return pass()
	}
}
