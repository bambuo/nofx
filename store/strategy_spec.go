package store

import strategyDomain "nofx/domain/strategy"

const CurrentStrategySchemaVersion = strategyDomain.CurrentSchemaVersion

// Compile turns the persisted product schema into a validated executable
// strategy specification. Prompt sections, publication flags and other UI
// metadata are intentionally excluded.
func (c StrategyConfig) Compile() (*strategyDomain.Spec, error) {
	in := strategyDomain.Input{
		SchemaVersion: c.SchemaVersion,
		Kind:          c.StrategyType,
		Language:      c.Language,
	}
	if c.StrategyType == "" || c.StrategyType == "ai_trading" {
		in.AI = &strategyDomain.AIInput{
			Universe: strategyDomain.UniverseInput{
				SourceType: c.CoinSource.SourceType, StaticCoins: c.CoinSource.StaticCoins,
				ExcludedCoins: c.CoinSource.ExcludedCoins, HyperMainLimit: c.CoinSource.HyperMainLimit,
				HyperRankLimit: c.CoinSource.HyperRankLimit, HyperRankCategory: c.CoinSource.HyperRankCategory,
				HyperRankDirection: c.CoinSource.HyperRankDirection,
			},
			Indicators: strategyDomain.IndicatorsInput{
				PrimaryTimeframe: c.Indicators.Klines.PrimaryTimeframe, PrimaryCount: c.Indicators.Klines.PrimaryCount,
				LongerTimeframe: c.Indicators.Klines.LongerTimeframe, LongerCount: c.Indicators.Klines.LongerCount,
				SelectedTimeframes: c.Indicators.Klines.SelectedTimeframes,
				EMAPeriods:         c.Indicators.EMAPeriods, RSIPeriods: c.Indicators.RSIPeriods,
				ATRPeriods: c.Indicators.ATRPeriods, BOLLPeriods: c.Indicators.BOLLPeriods,
			},
			Risk: strategyDomain.RiskInput{
				MaxPositions:      c.RiskControl.MaxPositions,
				BTCETHMaxLeverage: c.RiskControl.BTCETHMaxLeverage, AltcoinMaxLeverage: c.RiskControl.AltcoinMaxLeverage,
				BTCETHMaxPositionValueRatio:  c.RiskControl.BTCETHMaxPositionValueRatio,
				AltcoinMaxPositionValueRatio: c.RiskControl.AltcoinMaxPositionValueRatio,
				MaxMarginUsage:               c.RiskControl.MaxMarginUsage, MinPositionSize: c.RiskControl.MinPositionSize,
				MinRiskRewardRatio: c.RiskControl.MinRiskRewardRatio, MinConfidence: c.RiskControl.MinConfidence,
			},
		}
	} else if c.StrategyType == "grid_trading" && c.GridConfig != nil {
		g := c.GridConfig
		in.Grid = &strategyDomain.GridInput{
			Symbol: g.Symbol, GridCount: g.GridCount, TotalInvestment: g.TotalInvestment, Leverage: g.Leverage,
			UpperPrice: g.UpperPrice, LowerPrice: g.LowerPrice, UseATRBounds: g.UseATRBounds,
			ATRMultiplier: g.ATRMultiplier, Distribution: g.Distribution, MaxDrawdownPct: g.MaxDrawdownPct,
			StopLossPct: g.StopLossPct, DailyLossLimitPct: g.DailyLossLimitPct, UseMakerOnly: g.UseMakerOnly,
			EnableDirectionAdjust: g.EnableDirectionAdjust, DirectionBiasRatio: g.DirectionBiasRatio,
		}
	}
	return strategyDomain.Compile(in)
}
