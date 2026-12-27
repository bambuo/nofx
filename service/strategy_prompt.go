package service

import (
	"context"
	"fmt"
	"time"

	"nofx/kernel"
	"nofx/logger"
	"nofx/market"
	"nofx/mcp"
	_ "nofx/mcp/provider"
	"nofx/store"
)

// PromptConfigSummary 是提示词预览响应中的配置摘要。
type PromptConfigSummary struct {
	CoinSource      string `json:"coin_source"`
	PrimaryTF       string `json:"primary_tf"`
	BTCETHLeverage  int    `json:"btc_eth_leverage"`
	AltcoinLeverage int    `json:"altcoin_leverage"`
	MaxPositions    int    `json:"max_positions"`
}

// PromptPreview 是策略提示词预览结果。
type PromptPreview struct {
	SystemPrompt  string              `json:"system_prompt"`
	PromptVariant string              `json:"prompt_variant"`
	ConfigSummary PromptConfigSummary `json:"config_summary"`
}

// StrategyTestRunInput 是策略测试运行的输入。
type StrategyTestRunInput struct {
	Config        store.StrategyConfig
	PromptVariant string
	AIModelID     string
	RunRealAI     bool
}

// StrategyTestRunResult 是策略测试运行的结果。
type StrategyTestRunResult struct {
	SystemPrompt   string                 `json:"system_prompt"`
	UserPrompt     string                 `json:"user_prompt"`
	CandidateCount int                    `json:"candidate_count"`
	Candidates     []kernel.CandidateCoin `json:"candidates"`
	PromptVariant  string                 `json:"prompt_variant"`
	AIResponse     string                 `json:"ai_response"`
	AIError        string                 `json:"ai_error,omitempty"`
	Note           string                 `json:"note"`
}

// StrategyPromptService 提供策略提示词预览与测试运行用例。
type StrategyPromptService struct {
	store *store.Store
	// marketFetcher 可选行情取数器注入点（单测/负载用）；
	// nil 时回退 market.GetWithTimeframesContext。
	marketFetcher kernel.MarketDataFetcher
}

func NewStrategyPromptService(st *store.Store) *StrategyPromptService {
	return &StrategyPromptService{store: st}
}

// SetMarketDataFetcher 注入行情取数器（传 nil 恢复真实行情源）。
func (s *StrategyPromptService) SetMarketDataFetcher(fn kernel.MarketDataFetcher) {
	if s == nil {
		return
	}
	s.marketFetcher = fn
}

func (s *StrategyPromptService) fetchMarketData(ctx context.Context, symbol string, timeframes []string, primaryTimeframe string, count int) (*market.Data, error) {
	if s != nil && s.marketFetcher != nil {
		return s.marketFetcher(ctx, symbol, timeframes, primaryTimeframe, count)
	}
	return market.GetWithTimeframesContext(ctx, symbol, timeframes, primaryTimeframe, count)
}

// PreviewPrompt 为策略配置构建系统提示词与配置摘要。
func (s *StrategyPromptService) PreviewPrompt(cfg store.StrategyConfig, accountEquity float64, variant string) PromptPreview {
	if accountEquity <= 0 {
		accountEquity = 1000.0 // 默认模拟账户净值
	}
	if variant == "" {
		variant = "balanced"
	}

	engine := kernel.NewStrategyEngine(&cfg)
	systemPrompt := engine.BuildSystemPrompt(accountEquity, variant)

	return PromptPreview{
		SystemPrompt:  systemPrompt,
		PromptVariant: variant,
		ConfigSummary: PromptConfigSummary{
			CoinSource:      cfg.CoinSource.SourceType,
			PrimaryTF:       cfg.Indicators.Klines.PrimaryTimeframe,
			BTCETHLeverage:  cfg.RiskControl.BTCETHMaxLeverage,
			AltcoinLeverage: cfg.RiskControl.AltcoinMaxLeverage,
			MaxPositions:    cfg.RiskControl.MaxPositions,
		},
	}
}

// TestRun 获取候选币种与市场数据、构建提示词，并可选调用真实 AI 模型。
// 返回 error 仅表示候选币种获取失败（HTTP 层映射为 500）；AI 调用错误通过
// Result.AIError/AIResponse 返回，保持原接口响应契约。
func (s *StrategyPromptService) TestRun(ctx context.Context, userID string, in StrategyTestRunInput) (StrategyTestRunResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	variant := in.PromptVariant
	if variant == "" {
		variant = "balanced"
	}
	cfg := in.Config

	engine := kernel.NewStrategyEngine(&cfg)
	candidates, err := engine.GetCandidateCoinsContext(ctx)
	if err != nil {
		logger.Errorf("[API 错误] 获取候选币种失败：%v", err)
		return StrategyTestRunResult{}, err
	}

	// 获取时间周期配置
	timeframes := cfg.Indicators.Klines.SelectedTimeframes
	primaryTimeframe := cfg.Indicators.Klines.PrimaryTimeframe
	klineCount := cfg.Indicators.Klines.PrimaryCount

	// 如果未选择时间周期，使用默认值
	if len(timeframes) == 0 {
		// 向后兼容：使用主时间周期和较长时间周期
		if primaryTimeframe != "" {
			timeframes = append(timeframes, primaryTimeframe)
		} else {
			timeframes = append(timeframes, "3m")
		}
		if cfg.Indicators.Klines.LongerTimeframe != "" {
			timeframes = append(timeframes, cfg.Indicators.Klines.LongerTimeframe)
		}
	}
	if primaryTimeframe == "" {
		primaryTimeframe = timeframes[0]
	}
	if klineCount <= 0 {
		klineCount = 30
	}
	logger.Infof("📊 使用时间周期：%v，主周期：%s，K 线数量：%d", timeframes, primaryTimeframe, klineCount)

	// 获取真实市场数据（使用多个时间周期）
	marketDataMap := make(map[string]*market.Data)
	for _, coin := range candidates {
		data, err := s.fetchMarketData(ctx, coin.Symbol, timeframes, primaryTimeframe, klineCount)
		if err != nil {
			// 如果获取某个币种数据失败，记录日志但继续
			logger.Infof("⚠️  获取 %s 的市场数据失败：%v", coin.Symbol, err)
			continue
		}
		marketDataMap[coin.Symbol] = data
	}

	// 构建真实上下文（用于生成用户提示词）
	testContext := &kernel.Context{
		CurrentTime:    time.Now().UTC().Format("2006-01-02 15:04:05 UTC"),
		RuntimeMinutes: 0,
		CallCount:      1,
		Account: kernel.AccountInfo{
			TotalEquity:      1000.0,
			AvailableBalance: 1000.0,
			UnrealizedPnL:    0,
			TotalPnL:         0,
			TotalPnLPct:      0,
			MarginUsed:       0,
			MarginUsedPct:    0,
			PositionCount:    0,
		},
		Positions:      []kernel.PositionInfo{},
		CandidateCoins: candidates,
		PromptVariant:  variant,
		MarketDataMap:  marketDataMap,
	}

	// 构建系统提示词与用户提示词（使用真实市场数据）
	systemPrompt := engine.BuildSystemPrompt(1000.0, variant)
	userPrompt := engine.BuildUserPrompt(testContext)

	result := StrategyTestRunResult{
		SystemPrompt:   systemPrompt,
		UserPrompt:     userPrompt,
		CandidateCount: len(candidates),
		Candidates:     candidates,
		PromptVariant:  variant,
	}

	// 如果请求真实 AI 调用
	if in.RunRealAI && in.AIModelID != "" {
		aiResponse, aiErr := s.runRealAITest(userID, in.AIModelID, systemPrompt, userPrompt)
		if aiErr != nil {
			result.AIResponse = fmt.Sprintf("❌ AI call failed: %s", aiErr.Error())
			result.AIError = aiErr.Error()
			result.Note = "AI call error"
			return result, nil
		}
		result.AIResponse = aiResponse
		result.Note = "✅ Real AI test run successful"
		return result, nil
	}

	// 不实际调用 AI，只返回构建的提示词
	result.AIResponse = "Please select an AI model and click 'Run Test' to perform real AI analysis."
	result.Note = "AI model not selected or real AI call not enabled"
	return result, nil
}

// runRealAITest 使用用户配置的 AI 模型执行一次真实对话调用。
func (s *StrategyPromptService) runRealAITest(userID, modelID, systemPrompt, userPrompt string) (string, error) {
	model, err := s.store.AIModel().Get(userID, modelID)
	if err != nil {
		return "", fmt.Errorf("failed to get AI model: %w", err)
	}
	if !model.Enabled {
		return "", fmt.Errorf("AI model %s is not enabled", model.Name)
	}
	if model.APIKey == "" {
		return "", fmt.Errorf("AI model %s is missing API Key", model.Name)
	}

	provider := model.Provider
	apiKey := string(model.APIKey)

	aiClient := mcp.NewAIClientByProvider(provider)
	if aiClient == nil {
		aiClient = mcp.NewClient()
	}
	aiClient.SetAPIKey(apiKey, model.CustomAPIURL, model.CustomModelName)

	response, err := aiClient.CallWithMessages(systemPrompt, userPrompt)
	if err != nil {
		return "", fmt.Errorf("AI API call failed: %w", err)
	}
	return response, nil
}
