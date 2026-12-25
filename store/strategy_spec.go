package store

import strategyDomain "nofx/domain/strategy"

const CurrentStrategySchemaVersion = strategyDomain.CurrentSchemaVersion

// Compile 将持久化的产品配置转换为已校验的可执行策略规范。
// 提示词段落、发布标记和其他界面元数据被有意排除。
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
			Risk: c.RiskControl.RiskInput(),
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

func (r RiskControlConfig) RiskInput() strategyDomain.RiskInput {
	return strategyDomain.RiskInput{
		EnforceMarketRiskReward: r.EnforceMarketRiskReward,
		EnforceMaxMarginUsage:   r.EnforceMaxMarginUsage,
		EnforceMinConfidence:    r.EnforceMinConfidence,

		MaxPositions:      r.MaxPositions,
		BTCETHMaxLeverage: r.BTCETHMaxLeverage, AltcoinMaxLeverage: r.AltcoinMaxLeverage,
		BTCETHMaxPositionValueRatio:  r.BTCETHMaxPositionValueRatio,
		AltcoinMaxPositionValueRatio: r.AltcoinMaxPositionValueRatio,
		MaxMarginUsage:               r.MaxMarginUsage, MinPositionSize: r.MinPositionSize,
		MinRiskRewardRatio: r.MinRiskRewardRatio, MinConfidence: r.MinConfidence,
	}
}
