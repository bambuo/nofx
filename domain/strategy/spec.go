// strategy 包将产品配置校验为可执行策略规范。
// 提示词文案和发布元数据不属于该领域模型。
package strategy

import (
	"fmt"
	"math"
	"strings"

	"nofx/domain/risk"
)

const CurrentSchemaVersion = 1

type Kind string

const (
	KindAI   Kind = "ai_trading"
	KindGrid Kind = "grid_trading"
)

type Input struct {
	SchemaVersion int
	Kind          string
	Language      string
	AI            *AIInput
	Grid          *GridInput
}

type AIInput struct {
	Universe   UniverseInput
	Indicators IndicatorsInput
	Risk       RiskInput
}

type UniverseInput struct {
	SourceType         string
	StaticCoins        []string
	ExcludedCoins      []string
	HyperMainLimit     int
	HyperRankLimit     int
	HyperRankCategory  string
	HyperRankDirection string
}

type IndicatorsInput struct {
	PrimaryTimeframe   string
	PrimaryCount       int
	LongerTimeframe    string
	LongerCount        int
	SelectedTimeframes []string
	EMAPeriods         []int
	RSIPeriods         []int
	ATRPeriods         []int
	BOLLPeriods        []int
}

type RiskInput struct {
	EnforceMarketRiskReward bool
	EnforceMaxMarginUsage   bool
	EnforceMinConfidence    bool

	MaxPositions                 int
	BTCETHMaxLeverage            int
	AltcoinMaxLeverage           int
	BTCETHMaxPositionValueRatio  float64
	AltcoinMaxPositionValueRatio float64
	MaxMarginUsage               float64
	MinPositionSize              float64
	MinRiskRewardRatio           float64
	MinConfidence                int
}

type GridInput struct {
	Symbol                string
	GridCount             int
	TotalInvestment       float64
	Leverage              int
	UpperPrice            float64
	LowerPrice            float64
	UseATRBounds          bool
	ATRMultiplier         float64
	Distribution          string
	MaxDrawdownPct        float64
	StopLossPct           float64
	DailyLossLimitPct     float64
	UseMakerOnly          bool
	EnableDirectionAdjust bool
	DirectionBiasRatio    float64
}

type Spec struct {
	version  int
	kind     Kind
	language string
	ai       *AISpec
	grid     *GridSpec
}

type AISpec struct {
	universe   UniverseInput
	indicators IndicatorsInput
	risk       risk.Policy
}

type GridSpec struct{ GridInput }

func (s *Spec) Version() int     { return s.version }
func (s *Spec) Kind() Kind       { return s.kind }
func (s *Spec) Language() string { return s.language }
func (s *Spec) AI() *AISpec      { return s.ai }
func (s *Spec) Grid() *GridSpec  { return s.grid }

func (a *AISpec) Universe() UniverseInput {
	v := a.universe
	v.StaticCoins = append([]string(nil), v.StaticCoins...)
	v.ExcludedCoins = append([]string(nil), v.ExcludedCoins...)
	return v
}
func (a *AISpec) Indicators() IndicatorsInput {
	v := a.indicators
	v.SelectedTimeframes = append([]string(nil), v.SelectedTimeframes...)
	v.EMAPeriods = append([]int(nil), v.EMAPeriods...)
	v.RSIPeriods = append([]int(nil), v.RSIPeriods...)
	v.ATRPeriods = append([]int(nil), v.ATRPeriods...)
	v.BOLLPeriods = append([]int(nil), v.BOLLPeriods...)
	return v
}
func (a *AISpec) RiskPolicy() risk.Policy { return a.risk }
func (a *AISpec) MinConfidence() int      { return a.risk.Limits().MinConfidence }
func (a *AISpec) MaxMarginUsage() float64 { return a.risk.Limits().MaxMarginUsage }

func Compile(in Input) (*Spec, error) {
	version := in.SchemaVersion
	if version == 0 {
		version = CurrentSchemaVersion
	}
	if version > CurrentSchemaVersion {
		return nil, fmt.Errorf("strategy config schema_version %d is newer than supported version %d", version, CurrentSchemaVersion)
	}
	kind := Kind(strings.ToLower(strings.TrimSpace(in.Kind)))
	if kind == "" {
		kind = KindAI
	}
	language := strings.ToLower(strings.TrimSpace(in.Language))
	if language != "" && language != "zh" && language != "en" {
		return nil, fmt.Errorf("unsupported strategy language %q", in.Language)
	}
	spec := &Spec{version: version, kind: kind, language: language}
	switch kind {
	case KindAI:
		if in.AI == nil {
			return nil, fmt.Errorf("ai_trading strategy requires ai_config")
		}
		ai, err := compileAI(*in.AI)
		if err != nil {
			return nil, err
		}
		spec.ai = ai
	case KindGrid:
		if in.Grid == nil {
			return nil, fmt.Errorf("grid_trading strategy requires grid_config")
		}
		grid, err := compileGrid(*in.Grid)
		if err != nil {
			return nil, err
		}
		spec.grid = &grid
	default:
		return nil, fmt.Errorf("unsupported strategy_type %q", in.Kind)
	}
	return spec, nil
}

func compileAI(in AIInput) (*AISpec, error) {
	u := in.Universe
	switch strings.ToLower(strings.TrimSpace(u.SourceType)) {
	case "static":
		if len(u.StaticCoins) == 0 {
			return nil, fmt.Errorf("static coin_source requires at least one static coin")
		}
	case "hyper_all", "hyper_main", "hyper_rank":
		if u.HyperMainLimit < 0 || u.HyperRankLimit < 0 {
			return nil, fmt.Errorf("coin source limits cannot be negative")
		}
	default:
		return nil, fmt.Errorf("unsupported coin_source.source_type %q", u.SourceType)
	}
	ind := in.Indicators
	if !validTimeframe(ind.PrimaryTimeframe) {
		return nil, fmt.Errorf("unsupported primary_timeframe %q", ind.PrimaryTimeframe)
	}
	if ind.PrimaryCount <= 0 {
		return nil, fmt.Errorf("primary_count must be greater than 0")
	}
	if ind.LongerTimeframe != "" && !validTimeframe(ind.LongerTimeframe) {
		return nil, fmt.Errorf("unsupported longer_timeframe %q", ind.LongerTimeframe)
	}
	for _, periods := range []struct {
		name   string
		values []int
	}{{"ema_periods", ind.EMAPeriods}, {"rsi_periods", ind.RSIPeriods}, {"atr_periods", ind.ATRPeriods}, {"boll_periods", ind.BOLLPeriods}} {
		for _, period := range periods.values {
			if period <= 0 {
				return nil, fmt.Errorf("%s must contain positive periods", periods.name)
			}
		}
	}
	r := in.Risk
	if r.MaxPositions < 1 || r.MaxPositions > 50 {
		return nil, fmt.Errorf("max_positions must be between 1 and 50")
	}
	if r.BTCETHMaxLeverage < 1 || r.BTCETHMaxLeverage > 125 || r.AltcoinMaxLeverage < 1 || r.AltcoinMaxLeverage > 125 {
		return nil, fmt.Errorf("leverage limits must be between 1 and 125")
	}
	if !positiveFinite(r.BTCETHMaxPositionValueRatio) || !positiveFinite(r.AltcoinMaxPositionValueRatio) {
		return nil, fmt.Errorf("position value ratios must be greater than 0")
	}
	if !(r.MaxMarginUsage > 0 && r.MaxMarginUsage <= 1) {
		return nil, fmt.Errorf("max_margin_usage must be in (0, 1]")
	}
	if !positiveFinite(r.MinPositionSize) {
		return nil, fmt.Errorf("min_position_size must be greater than 0")
	}
	if !positiveFinite(r.MinRiskRewardRatio) {
		return nil, fmt.Errorf("min_risk_reward_ratio must be greater than 0")
	}
	if r.MinConfidence < 0 || r.MinConfidence > 100 {
		return nil, fmt.Errorf("min_confidence must be between 0 and 100")
	}
	policy := r.Policy()
	u.StaticCoins = append([]string(nil), u.StaticCoins...)
	u.ExcludedCoins = append([]string(nil), u.ExcludedCoins...)
	ind.SelectedTimeframes = append([]string(nil), ind.SelectedTimeframes...)
	ind.EMAPeriods = append([]int(nil), ind.EMAPeriods...)
	ind.RSIPeriods = append([]int(nil), ind.RSIPeriods...)
	ind.ATRPeriods = append([]int(nil), ind.ATRPeriods...)
	ind.BOLLPeriods = append([]int(nil), ind.BOLLPeriods...)
	return &AISpec{universe: u, indicators: ind, risk: policy}, nil
}

func compileGrid(in GridInput) (GridSpec, error) {
	if strings.TrimSpace(in.Symbol) == "" {
		return GridSpec{}, fmt.Errorf("grid_config.symbol is required")
	}
	if in.GridCount < 5 || in.GridCount > 50 {
		return GridSpec{}, fmt.Errorf("grid_count must be between 5 and 50")
	}
	if !positiveFinite(in.TotalInvestment) {
		return GridSpec{}, fmt.Errorf("total_investment must be greater than 0")
	}
	if in.Leverage < 1 || in.Leverage > 20 {
		return GridSpec{}, fmt.Errorf("grid leverage must be between 1 and 20")
	}
	if !in.UseATRBounds {
		if !positiveFinite(in.UpperPrice) || !positiveFinite(in.LowerPrice) || in.LowerPrice >= in.UpperPrice {
			return GridSpec{}, fmt.Errorf("grid bounds require 0 < lower_price < upper_price")
		}
	}
	if !positiveFinite(in.ATRMultiplier) {
		return GridSpec{}, fmt.Errorf("atr_multiplier must be greater than 0")
	}
	switch strings.ToLower(strings.TrimSpace(in.Distribution)) {
	case "uniform", "gaussian", "pyramid":
	default:
		return GridSpec{}, fmt.Errorf("unsupported grid distribution %q", in.Distribution)
	}
	for _, limit := range []struct {
		name  string
		value float64
	}{{"max_drawdown_pct", in.MaxDrawdownPct}, {"stop_loss_pct", in.StopLossPct}, {"daily_loss_limit_pct", in.DailyLossLimitPct}} {
		if limit.value < 0 || limit.value > 100 {
			return GridSpec{}, fmt.Errorf("%s must be between 0 and 100", limit.name)
		}
	}
	if in.DirectionBiasRatio < 0 || in.DirectionBiasRatio > 1 {
		return GridSpec{}, fmt.Errorf("direction_bias_ratio must be between 0 and 1")
	}
	return GridSpec{GridInput: in}, nil
}

func validTimeframe(v string) bool {
	switch strings.TrimSpace(v) {
	case "1m", "3m", "5m", "15m", "30m", "1h", "2h", "4h", "6h", "8h", "12h", "1d", "3d", "1w":
		return true
	default:
		return false
	}
}

func positiveFinite(v float64) bool {
	return v > 0 && !math.IsNaN(v) && !math.IsInf(v, 0)
}

// Policy 统一已编译策略、预检和执行回退路径的风控参数映射。
func (r RiskInput) Policy() risk.Policy {
	return risk.NewPolicy(risk.Limits{
		EnforceMarketRiskReward: r.EnforceMarketRiskReward,
		EnforceMaxMarginUsage:   r.EnforceMaxMarginUsage,
		EnforceMinConfidence:    r.EnforceMinConfidence,

		MaxPositions:                 r.MaxPositions,
		MajorMaxLeverage:             r.BTCETHMaxLeverage,
		AltcoinMaxLeverage:           r.AltcoinMaxLeverage,
		MajorMaxPositionValueRatio:   r.BTCETHMaxPositionValueRatio,
		AltcoinMaxPositionValueRatio: r.AltcoinMaxPositionValueRatio,
		MinPositionSizeUSD:           r.MinPositionSize,
		MinRiskRewardRatio:           r.MinRiskRewardRatio,
		MaxMarginUsage:               r.MaxMarginUsage,
		MinConfidence:                r.MinConfidence,
	})
}
