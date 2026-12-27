package service

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"nofx/market"
	"nofx/store"
)

func staticStrategyConfig() store.StrategyConfig {
	cfg := store.GetDefaultStrategyConfig("en")
	cfg.CoinSource = store.CoinSourceConfig{
		SourceType:  "static",
		StaticCoins: []string{"BTCUSDT"},
	}
	cfg.Indicators.Klines.PrimaryTimeframe = "15m"
	cfg.Indicators.Klines.PrimaryCount = 30
	cfg.Indicators.Klines.SelectedTimeframes = []string{"15m"}
	return cfg
}

func TestStrategyPromptPreviewDefaultsAndSummary(t *testing.T) {
	svc := NewStrategyPromptService(nil)
	cfg := staticStrategyConfig()
	cfg.RiskControl.BTCETHMaxLeverage = 7
	cfg.RiskControl.AltcoinMaxLeverage = 4
	cfg.RiskControl.MaxPositions = 5

	preview := svc.PreviewPrompt(cfg, 0, "")
	if preview.PromptVariant != "balanced" {
		t.Fatalf("默认 variant 应为 balanced，实际 %q", preview.PromptVariant)
	}
	if preview.SystemPrompt == "" {
		t.Fatal("应生成系统提示词")
	}
	if preview.ConfigSummary.CoinSource != "static" || preview.ConfigSummary.PrimaryTF != "15m" ||
		preview.ConfigSummary.BTCETHLeverage != 7 || preview.ConfigSummary.AltcoinLeverage != 4 ||
		preview.ConfigSummary.MaxPositions != 5 {
		t.Fatalf("配置摘要错误：%+v", preview.ConfigSummary)
	}

	custom := svc.PreviewPrompt(cfg, 5000, "aggressive")
	if custom.PromptVariant != "aggressive" {
		t.Fatalf("variant 应透传，实际 %q", custom.PromptVariant)
	}
}

func TestStrategyPromptTestRunWithoutRealAI(t *testing.T) {
	svc := NewStrategyPromptService(nil)
	var fetchedSymbol, fetchedPrimary string
	svc.SetMarketDataFetcher(func(_ context.Context, symbol string, _ []string, primary string, count int) (*market.Data, error) {
		fetchedSymbol, fetchedPrimary = symbol, primary
		return &market.Data{Symbol: symbol, CurrentPrice: 100}, nil
	})

	result, err := svc.TestRun(context.Background(), "u1", StrategyTestRunInput{Config: staticStrategyConfig()})
	if err != nil {
		t.Fatalf("TestRun: %v", err)
	}
	if fetchedSymbol != "BTCUSDT" || fetchedPrimary != "15m" {
		t.Fatalf("行情取数入参错误：symbol=%q primary=%q", fetchedSymbol, fetchedPrimary)
	}
	if result.CandidateCount != 1 || len(result.Candidates) != 1 || result.Candidates[0].Symbol != "BTCUSDT" {
		t.Fatalf("候选币种错误：%+v", result.Candidates)
	}
	if result.PromptVariant != "balanced" || result.SystemPrompt == "" || result.UserPrompt == "" {
		t.Fatalf("提示词未生成：variant=%q sys=%d user=%d", result.PromptVariant, len(result.SystemPrompt), len(result.UserPrompt))
	}
	if !strings.Contains(result.AIResponse, "Please select an AI model") ||
		result.Note != "AI model not selected or real AI call not enabled" || result.AIError != "" {
		t.Fatalf("未启用真实 AI 时的响应契约不符：%+v", result)
	}
}

func TestStrategyPromptTestRunCandidateError(t *testing.T) {
	svc := NewStrategyPromptService(nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := svc.TestRun(ctx, "u1", StrategyTestRunInput{Config: staticStrategyConfig()}); err == nil {
		t.Fatal("候选币种获取失败应返回错误")
	}
}

func TestStrategyPromptTestRunRealAIErrors(t *testing.T) {
	st, err := store.New(filepath.Join(t.TempDir(), "prompt.db"))
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	svc := NewStrategyPromptService(st)
	svc.SetMarketDataFetcher(func(_ context.Context, symbol string, _ []string, _ string, _ int) (*market.Data, error) {
		return &market.Data{Symbol: symbol, CurrentPrice: 100}, nil
	})

	run := func(modelID string) StrategyTestRunResult {
		t.Helper()
		res, err := svc.TestRun(context.Background(), "u1", StrategyTestRunInput{
			Config: staticStrategyConfig(), RunRealAI: true, AIModelID: modelID,
		})
		if err != nil {
			t.Fatalf("TestRun(%s): %v", modelID, err)
		}
		if res.Note != "AI call error" || !strings.Contains(res.AIResponse, "❌ AI call failed") || res.AIError == "" {
			t.Fatalf("AI 失败应内嵌到结果：%+v", res)
		}
		return res
	}

	// 模型不存在
	if res := run("missing-model"); !strings.Contains(res.AIError, "failed to get AI model") {
		t.Fatalf("模型不存在错误信息不符：%q", res.AIError)
	}

	// 模型被禁用
	if err := st.GormDB().Create(&store.AIModel{
		ID: "m-disabled", UserID: "u1", Name: "Disabled Model", Provider: "deepseek", Enabled: false,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if res := run("m-disabled"); !strings.Contains(res.AIError, "not enabled") {
		t.Fatalf("禁用模型错误信息不符：%q", res.AIError)
	}

	// 启用但缺少 API Key
	if err := st.GormDB().Create(&store.AIModel{
		ID: "m-nokey", UserID: "u1", Name: "No Key Model", Provider: "deepseek", Enabled: true, APIKey: "",
	}).Error; err != nil {
		t.Fatal(err)
	}
	if res := run("m-nokey"); !strings.Contains(res.AIError, "missing API Key") {
		t.Fatalf("缺 Key 模型错误信息不符：%q", res.AIError)
	}
}
