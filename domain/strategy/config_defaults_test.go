package strategy

import "testing"

func TestDefaultStrategyUsesHyperMainUniverse(t *testing.T) {
	cfg := GetDefaultStrategyConfig("zh")
	assertHyperMainDefault(t, cfg)
	if !cfg.Indicators.EnableRawKlines {
		t.Fatalf("raw klines must stay enabled")
	}
}

func TestHyperMainDefaultSurvivesClampAndNormalize(t *testing.T) {
	cfg := GetDefaultStrategyConfig("zh")
	cfg.CoinSource.UseHyperAll = true
	cfg.ClampLimits()
	assertHyperMainDefault(t, cfg)
	if cfg.CoinSource.UseHyperAll {
		t.Fatalf("hyper_main strategy must clear stale hyper_all flag: %+v", cfg.CoinSource)
	}
}

func TestEmptyCoinSourceInfersStatic(t *testing.T) {
	cfg := GetDefaultStrategyConfig("zh")
	cfg.CoinSource = CoinSourceConfig{}
	cfg.NormalizeProductSchema()
	if cfg.CoinSource.SourceType != "static" {
		t.Fatalf("empty coin source should normalize to static, got %+v", cfg.CoinSource)
	}
}

func TestLegacyVergexSourceFallsBackToStatic(t *testing.T) {
	cfg := GetDefaultStrategyConfig("zh")
	cfg.CoinSource = CoinSourceConfig{SourceType: "vergex_signal"}
	cfg.NormalizeProductSchema()
	if cfg.CoinSource.SourceType != "static" {
		t.Fatalf("removed source type should normalize to static, got %q", cfg.CoinSource.SourceType)
	}
}

func assertHyperMainDefault(t *testing.T, cfg StrategyConfig) {
	t.Helper()
	if cfg.CoinSource.SourceType != "hyper_main" || !cfg.CoinSource.UseHyperMain || cfg.CoinSource.HyperMainLimit != 10 {
		t.Fatalf("coin source = %+v, want hyper_main top 10 by volume", cfg.CoinSource)
	}
}
