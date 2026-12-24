package kernel

import (
	"fmt"
	"strings"

	tradingdomain "nofx/domain/trading"
	"nofx/logger"
	"nofx/market"
	"nofx/store"
)

// ============================================================================
// Decision Validation / Domain Proposal Construction
// ============================================================================

func validateDecisions(decisions []Decision, accountEquity float64, btcEthLeverage, altcoinLeverage int, btcEthPosRatio, altcoinPosRatio float64) error {
	_, err := buildDecisionProposals(decisions, accountEquity, preflightRiskPolicy(btcEthLeverage, altcoinLeverage, btcEthPosRatio, altcoinPosRatio))
	return err
}

func validateDecision(d *Decision, accountEquity float64, btcEthLeverage, altcoinLeverage int, btcEthPosRatio, altcoinPosRatio float64) error {
	_, err := proposalFromDecision(d, accountEquity, preflightRiskPolicy(btcEthLeverage, altcoinLeverage, btcEthPosRatio, altcoinPosRatio))
	return err
}

func preflightRiskPolicy(btcEthLeverage, altcoinLeverage int, btcEthPosRatio, altcoinPosRatio float64) tradingdomain.RiskPolicy {
	limits := tradingdomain.DefaultRiskLimits()
	limits.MajorMaxLeverage = btcEthLeverage
	limits.AltcoinMaxLeverage = altcoinLeverage
	limits.MajorMaxPositionValueRatio = btcEthPosRatio
	limits.AltcoinMaxPositionValueRatio = altcoinPosRatio
	return tradingdomain.NewRiskPolicy(limits)
}

func riskPolicyFromRiskControl(rc store.RiskControlConfig) tradingdomain.RiskPolicy {
	limits := tradingdomain.DefaultRiskLimits()
	limits.MaxPositions = rc.MaxPositions
	limits.MajorMaxLeverage = rc.BTCETHMaxLeverage
	limits.AltcoinMaxLeverage = rc.AltcoinMaxLeverage
	limits.MajorMaxPositionValueRatio = rc.BTCETHMaxPositionValueRatio
	limits.AltcoinMaxPositionValueRatio = rc.AltcoinMaxPositionValueRatio
	limits.MinPositionSizeUSD = rc.MinPositionSize
	limits.MinRiskRewardRatio = rc.MinRiskRewardRatio
	return tradingdomain.NewRiskPolicy(limits)
}

// buildDecisionProposals is the single boundary where flat AI DTOs become
// validated domain proposals. The DTO is adjusted in place only so existing
// audit/API output reflects the leverage and notional that were accepted.
func buildDecisionProposals(decisions []Decision, accountEquity float64, policy tradingdomain.RiskPolicy) ([]tradingdomain.Proposal, error) {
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

func proposalFromDecision(d *Decision, accountEquity float64, policy tradingdomain.RiskPolicy) (tradingdomain.Proposal, error) {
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
		class := tradingdomain.ClassifyAsset(d.Symbol, market.IsXyzDexAsset(d.Symbol))
		review, err := policy.PreflightOpen(open, accountEquity, class)
		if err != nil {
			return nil, err
		}
		for _, adjustment := range review.Adjustments {
			if adjustment.Code == "leverage_clamped" {
				logger.Infof("⚠️  [Leverage Fallback] %s %s", d.Symbol, adjustment.Message)
			}
		}
		d.Leverage = review.Proposal.Leverage()
		d.PositionSizeUSD = review.Proposal.NotionalUSD()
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
