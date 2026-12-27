package risk

import (
	"math"
	"strings"

	"github.com/shopspring/decimal"
)

// AssetClass 选择交易对象的风控档位。XYZ 传统金融资产与 BTC/ETH 共用较高的
// 名义价值和杠杆档位，但仅 BTC/ETH 使用旧的 60 USDT 最低开仓检查。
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

// Limits 是风控策略的完整确定性输入，零值会在 NewPolicy 中归一化为生产默认值。
type Limits struct {
	EnforceMarketRiskReward bool
	EnforceMaxMarginUsage   bool
	EnforceMinConfidence    bool

	MaxPositions                 int
	MajorMaxLeverage             int
	AltcoinMaxLeverage           int
	MajorMaxPositionValueRatio   float64
	AltcoinMaxPositionValueRatio float64
	MinPositionSizeUSD           float64
	BTCETHMinEntryUSD            float64
	AltcoinMinEntryUSD           float64
	MinRiskRewardRatio           float64
	MaxMarginUsage               float64
	MinConfidence                int
}

func DefaultLimits() Limits {
	return Limits{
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

type Policy struct {
	limits Limits
	// dec 是 Limits 的十进制计算形态，在构造时一次性转换；
	// Limits 的 float 形态仅为配置与审计访问保留。
	dec decimalLimits
}

type decimalLimits struct {
	majorMaxPositionValueRatio   decimal.Decimal
	altcoinMaxPositionValueRatio decimal.Decimal
	minPositionSizeUSD           decimal.Decimal
	btcethMinEntryUSD            decimal.Decimal
	altcoinMinEntryUSD           decimal.Decimal
	minRiskRewardRatio           decimal.Decimal
	maxMarginUsage               decimal.Decimal
}

func newDecimalLimits(l Limits) decimalLimits {
	return decimalLimits{
		majorMaxPositionValueRatio:   decimal.NewFromFloat(l.MajorMaxPositionValueRatio),
		altcoinMaxPositionValueRatio: decimal.NewFromFloat(l.AltcoinMaxPositionValueRatio),
		minPositionSizeUSD:           decimal.NewFromFloat(l.MinPositionSizeUSD),
		btcethMinEntryUSD:            decimal.NewFromFloat(l.BTCETHMinEntryUSD),
		altcoinMinEntryUSD:           decimal.NewFromFloat(l.AltcoinMinEntryUSD),
		minRiskRewardRatio:           decimal.NewFromFloat(l.MinRiskRewardRatio),
		maxMarginUsage:               decimal.NewFromFloat(l.MaxMarginUsage),
	}
}

func NewPolicy(limits Limits) Policy {
	defaults := DefaultLimits()
	if limits.MaxPositions <= 0 {
		limits.MaxPositions = defaults.MaxPositions
	}
	if limits.MajorMaxLeverage <= 0 {
		limits.MajorMaxLeverage = defaults.MajorMaxLeverage
	}
	if limits.AltcoinMaxLeverage <= 0 {
		limits.AltcoinMaxLeverage = defaults.AltcoinMaxLeverage
	}
	if !positive(limits.MajorMaxPositionValueRatio) {
		limits.MajorMaxPositionValueRatio = defaults.MajorMaxPositionValueRatio
	}
	if !positive(limits.AltcoinMaxPositionValueRatio) {
		limits.AltcoinMaxPositionValueRatio = defaults.AltcoinMaxPositionValueRatio
	}
	if !positive(limits.MinPositionSizeUSD) {
		limits.MinPositionSizeUSD = defaults.MinPositionSizeUSD
	}
	if !positive(limits.BTCETHMinEntryUSD) {
		limits.BTCETHMinEntryUSD = defaults.BTCETHMinEntryUSD
	}
	if !positive(limits.AltcoinMinEntryUSD) {
		limits.AltcoinMinEntryUSD = defaults.AltcoinMinEntryUSD
	}
	if !positive(limits.MinRiskRewardRatio) {
		limits.MinRiskRewardRatio = defaults.MinRiskRewardRatio
	}
	return Policy{limits: limits, dec: newDecimalLimits(limits)}
}

func (p Policy) Limits() Limits { return p.limits }

func (p Policy) maxLeverage(class AssetClass) int {
	if class.usesMajorLimits() {
		return p.limits.MajorMaxLeverage
	}
	return p.limits.AltcoinMaxLeverage
}

func (p Policy) maxNotionalRatio(class AssetClass) decimal.Decimal {
	if class.usesMajorLimits() {
		return p.dec.majorMaxPositionValueRatio
	}
	return p.dec.altcoinMaxPositionValueRatio
}

func (p Policy) minPreflightEntry(class AssetClass) decimal.Decimal {
	if class == AssetBTCETH {
		return p.dec.btcethMinEntryUSD
	}
	return p.dec.altcoinMinEntryUSD
}

func positive(n float64) bool { return n > 0 && !math.IsInf(n, 0) }
