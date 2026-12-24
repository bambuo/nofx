package trading

import (
	"fmt"
	"math"
	"strings"
)

// AssetClass selects the risk tier for an instrument. XYZ TradFi instruments
// share the larger notional/leverage tier with BTC/ETH, while only BTC/ETH use
// the legacy 60 USDT minimum entry check.
type AssetClass uint8

const (
	AssetAltcoin AssetClass = iota
	AssetBTCETH
	AssetXYZ
)

func (c AssetClass) usesMajorLimits() bool { return c == AssetBTCETH || c == AssetXYZ }

func ClassifyAsset(symbol string, isXYZ bool) AssetClass {
	if isXYZ {
		return AssetXYZ
	}
	upper := strings.ToUpper(strings.TrimSpace(symbol))
	if strings.HasPrefix(upper, "BTC") || strings.HasPrefix(upper, "ETH") {
		return AssetBTCETH
	}
	return AssetAltcoin
}

// RiskLimits is the complete deterministic input to the risk policy. Zero
// values are normalized to the production defaults by NewRiskPolicy.
type RiskLimits struct {
	MaxPositions                 int
	MajorMaxLeverage             int
	AltcoinMaxLeverage           int
	MajorMaxPositionValueRatio   float64
	AltcoinMaxPositionValueRatio float64
	MinPositionSizeUSD           float64
	BTCETHMinEntryUSD            float64
	AltcoinMinEntryUSD           float64
	MinRiskRewardRatio           float64
}

func DefaultRiskLimits() RiskLimits {
	return RiskLimits{
		MaxPositions:                 3,
		MajorMaxLeverage:             10,
		AltcoinMaxLeverage:           5,
		MajorMaxPositionValueRatio:   5,
		AltcoinMaxPositionValueRatio: 1,
		MinPositionSizeUSD:           12,
		BTCETHMinEntryUSD:            60,
		AltcoinMinEntryUSD:           12,
		MinRiskRewardRatio:           3,
	}
}

type RiskPolicy struct {
	limits RiskLimits
}

func NewRiskPolicy(limits RiskLimits) RiskPolicy {
	defaults := DefaultRiskLimits()
	if limits.MaxPositions <= 0 {
		limits.MaxPositions = defaults.MaxPositions
	}
	if limits.MajorMaxLeverage <= 0 {
		limits.MajorMaxLeverage = defaults.MajorMaxLeverage
	}
	if limits.AltcoinMaxLeverage <= 0 {
		limits.AltcoinMaxLeverage = defaults.AltcoinMaxLeverage
	}
	if limits.MajorMaxPositionValueRatio <= 0 {
		limits.MajorMaxPositionValueRatio = defaults.MajorMaxPositionValueRatio
	}
	if limits.AltcoinMaxPositionValueRatio <= 0 {
		limits.AltcoinMaxPositionValueRatio = defaults.AltcoinMaxPositionValueRatio
	}
	if limits.MinPositionSizeUSD <= 0 {
		limits.MinPositionSizeUSD = defaults.MinPositionSizeUSD
	}
	if limits.BTCETHMinEntryUSD <= 0 {
		limits.BTCETHMinEntryUSD = defaults.BTCETHMinEntryUSD
	}
	if limits.AltcoinMinEntryUSD <= 0 {
		limits.AltcoinMinEntryUSD = defaults.AltcoinMinEntryUSD
	}
	if limits.MinRiskRewardRatio <= 0 {
		limits.MinRiskRewardRatio = defaults.MinRiskRewardRatio
	}
	return RiskPolicy{limits: limits}
}

func (p RiskPolicy) Limits() RiskLimits { return p.limits }

type RiskAdjustment struct {
	Code    string
	Message string
}

type OpenPreflight struct {
	Proposal    OpenPosition
	Adjustments []RiskAdjustment
}

// PreflightOpen applies proposal-level constraints that do not need live
// positions or free margin: leverage ownership, configured notional ceiling,
// minimum entry size and risk/reward. The AI engine uses this before accepting
// the response into the executable plan.
func (p RiskPolicy) PreflightOpen(open OpenPosition, accountEquity float64, class AssetClass) (OpenPreflight, error) {
	result := OpenPreflight{Proposal: open}
	maxLeverage := p.maxLeverage(class)
	if open.leverage > maxLeverage {
		before := open.leverage
		open = open.WithSizing(maxLeverage, open.notionalUSD)
		result.Proposal = open
		result.Adjustments = append(result.Adjustments, RiskAdjustment{
			Code: "leverage_clamped", Message: fmt.Sprintf("leverage exceeded (%dx > %dx), adjusted to %dx", before, maxLeverage, maxLeverage),
		})
	}

	if accountEquity <= 0 || math.IsNaN(accountEquity) || math.IsInf(accountEquity, 0) {
		return OpenPreflight{}, fmt.Errorf("account equity must be greater than 0: %.2f", accountEquity)
	}
	maxNotional := accountEquity * p.maxNotionalRatio(class)
	if open.notionalUSD > maxNotional*1.01 {
		return OpenPreflight{}, fmt.Errorf("single coin position value cannot exceed %.0f USDT (%.1fx account equity), actual: %.0f", maxNotional, p.maxNotionalRatio(class), open.notionalUSD)
	}

	minEntry := p.minPreflightEntry(class)
	if open.notionalUSD < minEntry {
		if class == AssetBTCETH {
			return OpenPreflight{}, fmt.Errorf("opening amount too small (%.2f USDT), must be ≥%.2f USDT", open.notionalUSD, minEntry)
		}
		return OpenPreflight{}, fmt.Errorf("opening amount too small (%.2f USDT), must be ≥%.2f USDT", open.notionalUSD, minEntry)
	}

	rr, riskPct, rewardPct := riskReward(open)
	if rr < p.limits.MinRiskRewardRatio {
		return OpenPreflight{}, fmt.Errorf("risk/reward ratio too low (%.2f:1), must be ≥%.1f:1 [risk: %.2f%% reward: %.2f%%] [stop loss: %.2f take profit: %.2f]",
			rr, p.limits.MinRiskRewardRatio, riskPct, rewardPct, open.stopLoss, open.takeProfit)
	}
	return result, nil
}

type ExecutionRiskContext struct {
	AssetClass       AssetClass
	EquityUSD        float64
	AvailableBalance float64
	OpenPositions    int
}

type OpenExecutionReview struct {
	Proposal    OpenPosition
	Adjustments []RiskAdjustment
}

// ReviewOpenForExecution is the authoritative sizing pass immediately before
// an order is submitted. It uses fresh balance and position counts and returns
// the exact leverage/notional that may be executed.
func (p RiskPolicy) ReviewOpenForExecution(open OpenPosition, ctx ExecutionRiskContext) (OpenExecutionReview, error) {
	if ctx.OpenPositions >= p.limits.MaxPositions {
		return OpenExecutionReview{}, fmt.Errorf("❌ [RISK CONTROL] Already at max positions (%d/%d)", ctx.OpenPositions, p.limits.MaxPositions)
	}
	result := OpenExecutionReview{Proposal: open}
	maxLeverage := p.maxLeverage(ctx.AssetClass)
	if open.leverage > maxLeverage {
		before := open.leverage
		open = open.WithSizing(maxLeverage, open.notionalUSD)
		result.Proposal = open
		result.Adjustments = append(result.Adjustments, RiskAdjustment{
			Code: "leverage_clamped", Message: fmt.Sprintf("leverage %.0fx exceeded policy %.0fx", float64(before), float64(maxLeverage)),
		})
	}
	if math.IsNaN(ctx.EquityUSD) || ctx.EquityUSD < 0 {
		return OpenExecutionReview{}, fmt.Errorf("❌ [RISK CONTROL] Invalid account equity")
	}
	maxNotional := ctx.EquityUSD * p.maxNotionalRatio(ctx.AssetClass)
	if open.notionalUSD > maxNotional {
		before := open.notionalUSD
		open = open.WithSizing(open.leverage, maxNotional)
		result.Proposal = open
		result.Adjustments = append(result.Adjustments, RiskAdjustment{
			Code: "notional_capped", Message: fmt.Sprintf("position %.2f USDT capped to %.2f USDT (equity %.2f × %.1fx)", before, maxNotional, ctx.EquityUSD, p.maxNotionalRatio(ctx.AssetClass)),
		})
	}

	// Leave a buffer for fees, margin overhead and price movement between sizing
	// and submission.
	const (
		marginOverheadFactor     = 1.01
		takerFeeRate             = 0.001
		positionSizeSafetyFactor = 0.98
	)
	if ctx.AvailableBalance < 0 {
		return OpenExecutionReview{}, fmt.Errorf("❌ [RISK CONTROL] Invalid available balance")
	}
	marginFactor := marginOverheadFactor/float64(open.leverage) + takerFeeRate
	maxAffordable := ctx.AvailableBalance / marginFactor
	if open.notionalUSD > maxAffordable {
		before := open.notionalUSD
		actual := maxAffordable * positionSizeSafetyFactor
		open = open.WithSizing(open.leverage, actual)
		result.Proposal = open
		result.Adjustments = append(result.Adjustments, RiskAdjustment{
			Code: "margin_capped", Message: fmt.Sprintf("position size %.2f exceeds max affordable %.2f, auto-reducing to %.2f", before, maxAffordable, actual),
		})
	}
	if open.notionalUSD < p.limits.MinPositionSizeUSD {
		return OpenExecutionReview{}, fmt.Errorf("❌ [RISK CONTROL] Position %.2f USDT below minimum (%.2f USDT)", open.notionalUSD, p.limits.MinPositionSizeUSD)
	}
	return result, nil
}

func (p RiskPolicy) maxLeverage(class AssetClass) int {
	if class.usesMajorLimits() {
		return p.limits.MajorMaxLeverage
	}
	return p.limits.AltcoinMaxLeverage
}

func (p RiskPolicy) maxNotionalRatio(class AssetClass) float64 {
	if class.usesMajorLimits() {
		return p.limits.MajorMaxPositionValueRatio
	}
	return p.limits.AltcoinMaxPositionValueRatio
}

func (p RiskPolicy) minPreflightEntry(class AssetClass) float64 {
	if class == AssetBTCETH {
		return p.limits.BTCETHMinEntryUSD
	}
	return p.limits.AltcoinMinEntryUSD
}

func riskReward(open OpenPosition) (ratio, riskPct, rewardPct float64) {
	// Preserve the established 20% implied-entry reference used by the AI
	// decision validator. This is a sanity ratio, not an execution fill price.
	entry := open.stopLoss + (open.takeProfit-open.stopLoss)*0.2
	if entry == 0 {
		return 0, 0, 0
	}
	if open.side == PositionLong {
		riskPct = (entry - open.stopLoss) / entry * 100
		rewardPct = (open.takeProfit - entry) / entry * 100
	} else {
		riskPct = (open.stopLoss - entry) / entry * 100
		rewardPct = (entry - open.takeProfit) / entry * 100
	}
	if riskPct > 0 {
		ratio = rewardPct / riskPct
	}
	return ratio, riskPct, rewardPct
}

// SortProposals returns close intents first, entries second and hold/wait last
// while preserving original order inside each priority class.
func SortProposals(proposals []Proposal) []Proposal {
	if len(proposals) <= 1 {
		return proposals
	}
	priority := func(p Proposal) int {
		if p == nil {
			return 999
		}
		switch {
		case p.Action().IsClose():
			return 1
		case p.Action().IsOpen():
			return 2
		default:
			return 3
		}
	}
	out := append([]Proposal(nil), proposals...)
	for i := 0; i < len(out)-1; i++ {
		for j := i + 1; j < len(out); j++ {
			if priority(out[i]) > priority(out[j]) {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}
