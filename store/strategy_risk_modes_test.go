package store

import (
	"encoding/json"
	"testing"
)

func TestRiskModesSurviveStrategySaveAndPatch(t *testing.T) {
	original := GetDefaultStrategyConfig("zh")
	limits := original.RiskControl.RiskInput().Policy().Limits()
	if limits.EnforceMarketRiskReward || limits.EnforceMaxMarginUsage || limits.EnforceMinConfidence {
		t.Fatal("new strategy should observe all three rules")
	}

	apply := func(base StrategyConfig, raw string) StrategyConfig {
		t.Helper()
		var patch map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &patch); err != nil {
			t.Fatal(err)
		}
		config, err := MergeStrategyConfig(base, patch)
		if err != nil {
			t.Fatal(err)
		}
		return config
	}
	enabled := apply(original, `{"ai_config":{"risk_control":{"enforce_market_risk_reward":true,"enforce_max_margin_usage":true,"enforce_min_confidence":true}}}`)
	saved, err := json.Marshal(enabled)
	if err != nil {
		t.Fatal(err)
	}
	var reloaded StrategyConfig
	if err := json.Unmarshal(saved, &reloaded); err != nil {
		t.Fatal(err)
	}
	spec, err := reloaded.Compile()
	if err != nil {
		t.Fatal(err)
	}
	limits = spec.AI().RiskPolicy().Limits()
	if !limits.EnforceMarketRiskReward || !limits.EnforceMaxMarginUsage || !limits.EnforceMinConfidence {
		t.Fatalf("enforcement lost after reload: %+v", limits)
	}

	reverted := apply(reloaded, `{"ai_config":{"risk_control":{"enforce_min_confidence":false}}}`)
	limits = reverted.RiskControl.RiskInput().Policy().Limits()
	if !limits.EnforceMarketRiskReward || !limits.EnforceMaxMarginUsage || limits.EnforceMinConfidence ||
		reverted.RiskControl.MinConfidence != original.RiskControl.MinConfidence {
		t.Fatalf("partial update changed unrelated settings: %+v", limits)
	}
}
