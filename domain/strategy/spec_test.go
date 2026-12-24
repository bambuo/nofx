package strategy

import "testing"

func validAIInput() Input {
	return Input{Kind: "ai_trading", Language: "zh", AI: &AIInput{
		Universe:   UniverseInput{SourceType: "static", StaticCoins: []string{"BTCUSDT"}},
		Indicators: IndicatorsInput{PrimaryTimeframe: "15m", PrimaryCount: 30, EMAPeriods: []int{20, 50}},
		Risk: RiskInput{
			MaxPositions: 3, BTCETHMaxLeverage: 10, AltcoinMaxLeverage: 5,
			BTCETHMaxPositionValueRatio: 5, AltcoinMaxPositionValueRatio: 1,
			MaxMarginUsage: 0.9, MinPositionSize: 12, MinRiskRewardRatio: 3, MinConfidence: 50,
		},
	}}
}

func TestCompileAITradingProducesExecutableRiskPolicy(t *testing.T) {
	spec, err := Compile(validAIInput())
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if spec.Version() != CurrentSchemaVersion || spec.Kind() != KindAI || spec.AI() == nil || spec.Grid() != nil {
		t.Fatalf("unexpected spec: %#v", spec)
	}
	if got := spec.AI().RiskPolicy().Limits().MaxPositions; got != 3 {
		t.Fatalf("max positions = %d", got)
	}
	if got := spec.AI().Universe().StaticCoins[0]; got != "BTCUSDT" {
		t.Fatalf("coin = %q", got)
	}
}

func TestCompileRejectsUnsupportedVersionAndVariant(t *testing.T) {
	in := validAIInput()
	in.SchemaVersion = CurrentSchemaVersion + 1
	if _, err := Compile(in); err == nil {
		t.Fatal("expected future schema version to be rejected")
	}
	in = Input{Kind: "grid_trading"}
	if _, err := Compile(in); err == nil {
		t.Fatal("expected missing grid_config to be rejected")
	}
	in = validAIInput()
	in.Kind = "unknown"
	if _, err := Compile(in); err == nil {
		t.Fatal("expected unknown strategy kind to be rejected")
	}
}

func TestCompileGridValidatesBoundsAndDistribution(t *testing.T) {
	in := Input{Kind: "grid_trading", Grid: &GridInput{
		Symbol: "BTCUSDT", GridCount: 10, TotalInvestment: 1000, Leverage: 3,
		UpperPrice: 120, LowerPrice: 80, ATRMultiplier: 2, Distribution: "gaussian",
		MaxDrawdownPct: 15, StopLossPct: 5, DailyLossLimitPct: 10, DirectionBiasRatio: 0.7,
	}}
	spec, err := Compile(in)
	if err != nil || spec.Kind() != KindGrid || spec.Grid() == nil {
		t.Fatalf("Compile grid = %#v, %v", spec, err)
	}
	in.Grid.LowerPrice = 130
	if _, err := Compile(in); err == nil {
		t.Fatal("expected inverted grid bounds to fail")
	}
	in.Grid.LowerPrice = 80
	in.Grid.Distribution = "custom"
	if _, err := Compile(in); err == nil {
		t.Fatal("expected unsupported distribution to fail")
	}
}
