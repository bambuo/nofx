package kernel

import (
	"fmt"
	"math"
	"strings"

	"github.com/shopspring/decimal"

	"nofx/domain/risk"
	tradingdomain "nofx/domain/trading"
	"nofx/logger"
	"nofx/market"
)

// ============================================================================
// 决策校验 / 领域提议构建
// ============================================================================

func validateDecisions(decisions []Decision, accountEquity float64, btcEthLeverage, altcoinLeverage int, btcEthPosRatio, altcoinPosRatio float64) error {
	_, err := buildDecisionProposals(decisions, accountEquity, preflightRiskPolicy(btcEthLeverage, altcoinLeverage, btcEthPosRatio, altcoinPosRatio))
	return err
}

func validateDecision(d *Decision, accountEquity float64, btcEthLeverage, altcoinLeverage int, btcEthPosRatio, altcoinPosRatio float64) error {
	_, err := proposalFromDecision(d, accountEquity, preflightRiskPolicy(btcEthLeverage, altcoinLeverage, btcEthPosRatio, altcoinPosRatio))
	return err
}

func preflightRiskPolicy(btcEthLeverage, altcoinLeverage int, btcEthPosRatio, altcoinPosRatio float64) risk.Policy {
	limits := risk.DefaultLimits()
	limits.MajorMaxLeverage = btcEthLeverage
	limits.AltcoinMaxLeverage = altcoinLeverage
	limits.MajorMaxPositionValueRatio = btcEthPosRatio
	limits.AltcoinMaxPositionValueRatio = altcoinPosRatio
	return risk.NewPolicy(limits)
}

// preflightEquity 把浮点账户净值转入十进制风控。NaN/Inf 映射为 0，
// 让风控的 equity 校验拒绝，与旧 float 路径行为一致且避免转换 panic。
func preflightEquity(v float64) decimal.Decimal {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return decimal.Zero
	}
	return decimal.NewFromFloat(v)
}

// buildDecisionProposals 是扁平 AI DTO 转换为
// 经校验领域提议的唯一边界。原地调整 DTO 只是为了让现有
// 审计/API 输出反映已接受的杠杆和名义价值。
func buildDecisionProposals(decisions []Decision, accountEquity float64, policy risk.Policy) ([]tradingdomain.Proposal, error) {
	proposals := make([]tradingdomain.Proposal, 0, len(decisions))
	for i := range decisions {
		proposal, err := proposalFromDecision(&decisions[i], accountEquity, policy)
		if err != nil {
			return nil, fmt.Errorf("decision #%d validation failed: %w", i+1, err)
		}
		proposals = append(proposals, proposal)
	}
	return proposals, nil
}

func proposalFromDecision(d *Decision, accountEquity float64, policy risk.Policy) (tradingdomain.Proposal, error) {
	action, err := tradingdomain.ParseAction(d.Action)
	if err != nil {
		return nil, err
	}
	switch action {
	case tradingdomain.ActionOpenLong, tradingdomain.ActionOpenShort:
		side := tradingdomain.PositionLong
		if action == tradingdomain.ActionOpenShort {
			side = tradingdomain.PositionShort
		}
		open, err := tradingdomain.NewOpenPosition(tradingdomain.OpenPositionInput{
			Symbol: d.Symbol, Side: side, Leverage: d.Leverage, NotionalUSD: d.PositionSizeUSD,
			StopLoss: d.StopLoss, TakeProfit: d.TakeProfit, Confidence: d.Confidence, Reasoning: d.Reasoning,
		})
		if err != nil {
			return nil, err
		}
		class := risk.ClassifyAsset(d.Symbol, market.IsXyzDexAsset(d.Symbol))
		review, err := policy.PreflightOpen(open, preflightEquity(accountEquity), class)
		d.Preflight = review.Trace
		if err != nil {
			return nil, err
		}
		for _, adjustment := range review.Adjustments {
			if adjustment.ID == risk.MaxLeverage {
				logger.Infof("⚠️  [杠杆回退] %s %s", d.Symbol, adjustment.Message)
			}
		}
		d.Leverage = review.Proposal.Leverage()
		d.PositionSizeUSD = review.Proposal.Notional().InexactFloat64()
		return review.Proposal, nil
	case tradingdomain.ActionCloseLong, tradingdomain.ActionCloseShort:
		side := tradingdomain.PositionLong
		if action == tradingdomain.ActionCloseShort {
			side = tradingdomain.PositionShort
		}
		return tradingdomain.NewClosePosition(tradingdomain.ClosePositionInput{
			Symbol: d.Symbol, Side: side, Confidence: d.Confidence, Reasoning: d.Reasoning,
		})
	case tradingdomain.ActionHold, tradingdomain.ActionWait:
		if strings.TrimSpace(d.Symbol) == "" {
			d.Symbol = "ALL"
		}
		return tradingdomain.NewHold(tradingdomain.HoldInput{
			Symbol: d.Symbol, Wait: action == tradingdomain.ActionWait, Confidence: d.Confidence, Reasoning: d.Reasoning,
		})
	default:
		return nil, fmt.Errorf("invalid action: %s", d.Action)
	}
}
